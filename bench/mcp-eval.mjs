#!/usr/bin/env node
// Two-phase live MCP contract verifier and multi-model OpenRouter tool-use benchmark harness.
//
//   node bench/mcp-eval.mjs --url https://your-hub.example.com [--expect-version <semver>]
//                           [--companion-url https://your-docs.example.com/page/]
//                           [--contracts-only | --llm-only] [--models auto|csv] [--out report.json]
//
// Reads credentials from environment variables (EDGEFETCH_URL / EDGEFETCH_BASE_URL,
// EDGEFETCH_TOKEN / EDGEFETCH_API_KEY / CALLER_TOKEN, OPENROUTER_API_KEY, EDGEFETCH_EVAL_COMPANION_URL)
// or bench/compare/.env (gitignored). Secrets are redacted and never printed.

import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const DEFAULT_SITE_URL = 'https://edgefetch.dev/';
const DEFAULT_OPENROUTER_BASE = 'https://openrouter.ai/api/v1';
const RETRYABLE_OR_STATUSES = new Set([429, 502, 503, 504]);

const PREFERRED_MODELS = [
  { family: 'claude', prefix: 'anthropic/claude', preferred: ['anthropic/claude-sonnet-5.6', 'anthropic/claude-opus-5.6'] },
  { family: 'gpt', prefix: 'openai/gpt', preferred: ['openai/gpt-6.2-sol-pro', 'openai/gpt-6.3-astra', 'openai/gpt-6.2-astra'] },
  { family: 'gemini', prefix: 'google/gemini', preferred: ['google/gemini-4-neon', 'google/gemini-helium', 'google/gemini-4-hydrogen'] },
  { family: 'grok', prefix: 'x-ai/grok', preferred: ['x-ai/grok-4.7', 'x-ai/grok-4.6', 'x-ai/grok-4.5'] },
];

export function parseDotEnv(text) {
  const out = {};
  for (const rawLine of String(text).split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith('#')) continue;
    const eq = line.indexOf('=');
    if (eq <= 0) continue;
    const key = line.slice(0, eq).trim();
    let val = line.slice(eq + 1).trim();
    if ((val.startsWith('"') && val.endsWith('"')) || (val.startsWith("'") && val.endsWith("'"))) {
      val = val.slice(1, -1);
    }
    if (key) out[key] = val;
  }
  return out;
}

export function redactSecrets(input, secrets = []) {
  let text = String(input ?? '');
  for (const s of secrets) {
    if (typeof s === 'string' && s.length >= 4) {
      text = text.split(s).join('[REDACTED]');
    }
  }
  text = text.replace(/\bBearer\s+[A-Za-z0-9._~+/=-]{4,}/gi, 'Bearer [REDACTED]');
  text = text.replace(/\b(sk-or-v1-[A-Za-z0-9_-]{8,}|ef_[A-Za-z0-9_-]{8,})\b/g, '[REDACTED]');
  return text;
}

function loadEnvConfig(env = process.env) {
  const envFile = join(HERE, 'compare', '.env');
  const fileVals = existsSync(envFile) ? parseDotEnv(readFileSync(envFile, 'utf8')) : {};
  const pick = (...keys) => {
    for (const k of keys) {
      const v = env[k] || fileVals[k];
      if (v && String(v).trim()) return String(v).trim();
    }
    return '';
  };
  return {
    baseUrl: pick('EDGEFETCH_URL', 'EDGEFETCH_BASE_URL') || 'http://127.0.0.1:8787',
    token: pick('EDGEFETCH_TOKEN', 'EDGEFETCH_API_KEY', 'CALLER_TOKEN'),
    openRouterKey: pick('OPENROUTER_API_KEY'),
    openRouterBase: pick('OPENROUTER_BASE_URL') || DEFAULT_OPENROUTER_BASE,
    companionUrl: pick('EDGEFETCH_EVAL_COMPANION_URL'),
  };
}

export function findInternalKeys(val, path = '$', found = []) {
  if (!val || typeof val !== 'object') return found;
  if (Array.isArray(val)) {
    val.forEach((item, i) => findInternalKeys(item, `${path}[${i}]`, found));
    return found;
  }
  for (const [k, v] of Object.entries(val)) {
    const next = `${path}.${k}`;
    if (k.startsWith('_')) found.push(next);
    findInternalKeys(v, next, found);
  }
  return found;
}

export function createMcpClient({ baseUrl, token, fetchImpl = fetch, secrets = [] }) {
  const endpoint = `${baseUrl.replace(/\/+$/, '')}/mcp`;
  const allSecrets = [token, ...secrets].filter(Boolean);
  let nextId = 1;

  async function rpc(method, params) {
    const id = nextId++;
    const headers = {
      'content-type': 'application/json',
      accept: 'application/json, text/event-stream',
      'mcp-protocol-version': '2025-11-25',
    };
    if (token) headers.authorization = `Bearer ${token}`;
    const t0 = performance.now();
    let res;
    try {
      res = await fetchImpl(endpoint, {
        method: 'POST',
        headers,
        body: JSON.stringify({ jsonrpc: '2.0', id, method, ...(params ? { params } : {}) }),
        signal: AbortSignal.timeout(90_000),
      });
    } catch (err) {
      throw new Error(`MCP ${method} network error: ${redactSecrets(err instanceof Error ? err.message : String(err), allSecrets)}`);
    }
    const elapsedMs = Math.round(performance.now() - t0);
    const ct = (res.headers.get('content-type') || '').toLowerCase();
    const raw = await res.text();
    if (!res.ok) {
      throw new Error(`MCP ${method} HTTP ${res.status}: ${redactSecrets(raw.slice(0, 300), allSecrets)}`);
    }
    let msg = null;
    if (ct.includes('text/event-stream')) {
      for (const block of raw.split(/\r?\n\r?\n/)) {
        const dataLines = block
          .split(/\r?\n/)
          .filter((l) => l.startsWith('data:'))
          .map((l) => l.slice(5).trim());
        if (!dataLines.length) continue;
        try {
          const parsed = JSON.parse(dataLines.join('\n'));
          if (parsed && (parsed.result !== undefined || parsed.error !== undefined)) msg = parsed;
        } catch {}
      }
    } else {
      try {
        msg = JSON.parse(raw);
      } catch {
        throw new Error(`MCP ${method} returned non-JSON body: ${redactSecrets(raw.slice(0, 200), allSecrets)}`);
      }
    }
    if (!msg) throw new Error(`MCP ${method} returned no JSON-RPC payload`);
    if (msg.error) throw new Error(`MCP ${method} JSON-RPC error: ${redactSecrets(JSON.stringify(msg.error), allSecrets)}`);
    return { result: msg.result, elapsedMs };
  }

  async function callTool(name, args = {}) {
    const { result, elapsedMs } = await rpc('tools/call', { name, arguments: args });
    const content = Array.isArray(result?.content) ? result.content : [];
    const textBlock = content.find((b) => b?.type === 'text' && typeof b.text === 'string');
    const imageBlock = content.find((b) => b?.type === 'image' && typeof b.data === 'string');
    let parsed = null;
    if (textBlock?.text) {
      try {
        parsed = JSON.parse(textBlock.text);
      } catch {}
    }
    return {
      isError: result?.isError === true,
      content,
      text: textBlock?.text ?? '',
      imageBlock: imageBlock ?? null,
      json: parsed,
      elapsedMs,
    };
  }

  return { rpc, callTool };
}

function sleep(ms) {
  return ms > 0 ? new Promise((r) => setTimeout(r, ms)) : Promise.resolve();
}

function checkEnvelope(name, call) {
  const issues = [];
  if (!call.json || typeof call.json !== 'object') {
    issues.push(`${name}: non-JSON reply`);
    return issues;
  }
  if (typeof call.json.via !== 'string' || !call.json.via) issues.push(`${name}: missing via`);
  if (typeof call.json.durationMs !== 'number' || !Number.isFinite(call.json.durationMs) || call.json.durationMs < 0) {
    issues.push(`${name}: missing numeric durationMs`);
  }
  const leaks = findInternalKeys(call.json);
  if (leaks.length > 0) issues.push(`${name}: leaked internal keys ${leaks.join(', ')}`);
  return issues;
}

export async function runContractSuite({
  baseUrl,
  token,
  expectVersion = '',
  siteUrl = DEFAULT_SITE_URL,
  companionUrl = '',
  politenessDelayMs = 1650,
  fetchImpl = fetch,
}) {
  const secrets = [token].filter(Boolean);
  const mcp = createMcpClient({ baseUrl, token, fetchImpl, secrets });
  const normalizedSite = siteUrl.endsWith('/') ? siteUrl : `${siteUrl}/`;
  const siteHost = new URL(normalizedSite).hostname;
  const probes = [];
  let toolsList = [];
  let discoveredVersion = expectVersion;

  const record = (id, status, via, durationMs, evidence) => {
    probes.push({ id, status, via: via ?? 'n/a', durationMs: durationMs ?? null, evidence: redactSecrets(evidence, secrets) });
  };

  // 0.0 initialize & tools/list
  try {
    const init = await mcp.rpc('initialize', {
      protocolVersion: '2025-11-25',
      capabilities: {},
      clientInfo: { name: 'edgefetch-mcp-eval', version: '1.0.0' },
    });
    const list = await mcp.rpc('tools/list');
    toolsList = Array.isArray(list.result?.tools) ? list.result.tools : [];
    const srvVer = init.result?.serverInfo?.version || '';
    if (!discoveredVersion && srvVer) discoveredVersion = srvVer;
    const issues = [];
    if (toolsList.length < 18) issues.push(`expected >=18 tools, got ${toolsList.length}`);
    if (expectVersion && srvVer !== expectVersion) issues.push(`serverInfo.version=${srvVer}, want ${expectVersion}`);
    record(
      '0.0 initialize & tools/list',
      issues.length === 0 ? 'PASS' : 'FAIL',
      'hub',
      init.elapsedMs + list.elapsedMs,
      issues.length === 0 ? `serverVersion=${srvVer}, tools=${toolsList.length}` : issues.join('; '),
    );
  } catch (err) {
    record('0.0 initialize & tools/list', 'FAIL', 'hub', null, err instanceof Error ? err.message : String(err));
  }

  // 0.1 list_agents
  try {
    const r = await mcp.callTool('list_agents', {});
    const issues = checkEnvelope('list_agents', r);
    const agents = Array.isArray(r.json?.agents) ? r.json.agents : [];
    const connected = Number(r.json?.connected ?? 0);
    if (r.isError || connected < 1) issues.push(`connected=${connected}`);
    if (r.json?.via !== 'hub') issues.push(`via=${r.json?.via}, want hub`);
    if (expectVersion) {
      const outdated = agents.filter((a) => a?.version !== expectVersion).map((a) => `${a?.siteId ?? '?'}:${a?.version ?? '?'}`);
      if (outdated.length > 0) issues.push(`nodes not on ${expectVersion}: ${outdated.join(', ')}`);
    }
    record(
      '0.1 fleet list_agents',
      issues.length === 0 ? 'PASS' : 'FAIL',
      r.json?.via,
      r.json?.durationMs,
      issues.length === 0 ? `connected=${connected}, versions=${agents.map((a) => a?.version).join(',')}` : issues.join('; '),
    );
  } catch (err) {
    record('0.1 fleet list_agents', 'FAIL', 'hub', null, err instanceof Error ? err.message : String(err));
  }

  // 0.2 parallel burst + 0.3 artifact seam & search
  try {
    const openapiUrl = `${normalizedSite}openapi.json`;
    const [scrapeRes, extRes, fetchRes] = await Promise.all([
      mcp.callTool('scrape', { url: normalizedSite }),
      mcp.callTool('find_extractors', { query: 'pypi', limit: 3 }),
      mcp.callTool('fetch_url', { url: openapiUrl, maxChars: 600 }),
    ]);
    const issues = [
      ...checkEnvelope('scrape', scrapeRes),
      ...checkEnvelope('find_extractors', extRes),
      ...checkEnvelope('fetch_url', fetchRes),
    ];
    if (scrapeRes.isError || scrapeRes.json?.ok !== true) issues.push('homepage scrape failed');
    if (expectVersion && !String(scrapeRes.json?.markdown || '').includes(expectVersion)) {
      issues.push(`homepage markdown missing ${expectVersion}`);
    }
    const matches = Array.isArray(extRes.json?.matches) ? extRes.json.matches : [];
    if (extRes.json?.via !== 'hub' || matches[0]?.id !== 'pypi-project') {
      issues.push(`find_extractors top=${matches[0]?.id ?? 'none'} via=${extRes.json?.via}`);
    }
    const fetchedItem = Array.isArray(fetchRes.json?.results) ? fetchRes.json.results[0] : null;
    const artifactId = fetchedItem?.artifactId || fetchRes.json?.artifactId || '';
    if (fetchRes.isError || fetchRes.json?.originStatus !== 200 || !artifactId) {
      issues.push(`fetch_url originStatus=${fetchRes.json?.originStatus} artifactId=${Boolean(artifactId)}`);
    }
    record(
      '0.2 parallel auth burst',
      issues.length === 0 ? 'PASS' : 'FAIL',
      `${scrapeRes.json?.via}/${extRes.json?.via}/${fetchRes.json?.via}`,
      fetchRes.json?.durationMs,
      issues.length === 0 ? `0 auth errors; pypi-project #1; openapi artifact ready` : issues.join('; '),
    );

    if (artifactId) {
      const preview = String(fetchedItem?.body || '');
      const nextOffset = Number(fetchedItem?.nextOffset ?? fetchRes.json?.nextCall?.arguments?.offset ?? preview.length);
      const [contRes, straddleRes, searchRes] = await Promise.all([
        mcp.callTool('read_artifact', { artifactId, offset: nextOffset, limit: 200 }),
        mcp.callTool('read_artifact', { artifactId, offset: Math.max(0, nextOffset - 10), limit: 30 }),
        mcp.callTool('search_artifact', { artifactId, text: discoveredVersion || 'openapi', limit: 3 }),
      ]);
      const artIssues = [
        ...checkEnvelope('read_artifact', contRes),
        ...checkEnvelope('read_artifact straddle', straddleRes),
        ...checkEnvelope('search_artifact', searchRes),
      ];
      if (contRes.isError) artIssues.push('read_artifact continuation returned isError=true');
      if (straddleRes.isError) artIssues.push('read_artifact straddle returned isError=true');
      if (searchRes.isError) artIssues.push('search_artifact returned isError=true');
      const contText = String(contRes.json?.text || '');
      const straddleText = String(straddleRes.json?.text || '');
      if (preview.length < 10 || contText.length < 20 || straddleText.length < 30) {
        artIssues.push(`insufficient seam text (preview=${preview.length}, cont=${contText.length}, straddle=${straddleText.length})`);
      } else {
        const expectedJoin = preview.slice(-10) + contText.slice(0, 20);
        if (straddleText !== expectedJoin) {
          artIssues.push(`seam mismatch at offset ${nextOffset}`);
        }
      }
      if (contRes.json?.via !== 'hub') artIssues.push(`read_artifact via=${contRes.json?.via}`);
      if (searchRes.json?.via !== 'hub' || Number(searchRes.json?.totalMatches ?? 0) < 1) {
        artIssues.push(`search_artifact via=${searchRes.json?.via} matches=${searchRes.json?.totalMatches}`);
      }
      record(
        '0.3 artifact seam & search',
        artIssues.length === 0 ? 'PASS' : 'FAIL',
        `${contRes.json?.via}/${searchRes.json?.via}`,
        contRes.json?.durationMs,
        artIssues.length === 0 ? `0 dropped/duplicated chars at offset ${nextOffset}; ${searchRes.json?.totalMatches} search matches` : artIssues.join('; '),
      );
    } else {
      record('0.3 artifact seam & search', 'FAIL', 'hub', null, 'skipped because fetch_url returned no artifactId');
    }
  } catch (err) {
    record('0.2/0.3 burst & artifacts', 'FAIL', 'hub', null, err instanceof Error ? err.message : String(err));
  }

  // 1a -> 1b -> 1c -> 1d companion cache isolation (only when --companion-url is provided)
  if (companionUrl) {
    try {
      const r1a = await mcp.callTool('scrape', { url: companionUrl, preferOriginMarkdown: true, maxAgeMs: 0 });
      const issues1a = checkEnvelope('scrape 1a', r1a);
      if (r1a.isError || r1a.json?.sourceUsed !== 'companion_markdown') {
        issues1a.push(`sourceUsed=${r1a.json?.sourceUsed}, want companion_markdown`);
      }
      if (!r1a.json?.etag || !r1a.json?.metadata?.originEtag) {
        issues1a.push(`missing etag/originEtag`);
      }
      record('1a companion scrape', issues1a.length === 0 ? 'PASS' : 'FAIL', r1a.json?.via, r1a.json?.durationMs, issues1a.length === 0 ? `sourceUsed=companion_markdown` : issues1a.join('; '));

      await sleep(politenessDelayMs);
      const r1b = await mcp.callTool('scrape', { url: companionUrl, preferOriginMarkdown: true, maxAgeMs: 0 });
      const issues1b = checkEnvelope('scrape 1b', r1b);
      if (r1b.json?.cached !== true || r1b.json?.revalidated !== true || r1b.json?.originStatus !== 304 || r1b.json?.sourceUsed !== 'companion_markdown') {
        issues1b.push(`cached=${r1b.json?.cached} revalidated=${r1b.json?.revalidated} originStatus=${r1b.json?.originStatus} sourceUsed=${r1b.json?.sourceUsed}`);
      }
      record('1b companion dual-ETag 304', issues1b.length === 0 ? 'PASS' : 'FAIL', r1b.json?.via, r1b.json?.durationMs, issues1b.length === 0 ? `304 revalidated companion_markdown` : issues1b.join('; '));

      await sleep(politenessDelayMs);
      const r1c = await mcp.callTool('scrape', { url: companionUrl, discoverLlmsTxt: false, maxAgeMs: 60_000 });
      const issues1c = checkEnvelope('scrape 1c', r1c);
      if (r1c.isError || r1c.json?.sourceUsed === 'companion_markdown') {
        issues1c.push(`sourceUsed=${r1c.json?.sourceUsed} must not be companion_markdown`);
      }
      record('1c discoverLlmsTxt:false', issues1c.length === 0 ? 'PASS' : 'FAIL', r1c.json?.via, r1c.json?.durationMs, issues1c.length === 0 ? `sourceUsed=${r1c.json?.sourceUsed}, cached=${r1c.json?.cached}` : issues1c.join('; '));

      await sleep(politenessDelayMs);
      const r1d = await mcp.callTool('scrape', { url: companionUrl, preferOriginMarkdown: true, maxAgeMs: 0 });
      const issues1d = checkEnvelope('scrape 1d', r1d);
      if (r1d.json?.cached !== true || r1d.json?.revalidated !== true || r1d.json?.originStatus !== 304 || r1d.json?.sourceUsed !== 'companion_markdown') {
        issues1d.push(`cache poisoned after 1c: cached=${r1d.json?.cached} revalidated=${r1d.json?.revalidated} originStatus=${r1d.json?.originStatus} sourceUsed=${r1d.json?.sourceUsed}`);
      }
      record('1d companion intact after 1c', issues1d.length === 0 ? 'PASS' : 'FAIL', r1d.json?.via, r1d.json?.durationMs, issues1d.length === 0 ? `304 companion_markdown preserved` : issues1d.join('; '));
    } catch (err) {
      record('1a-1d companion isolation', 'FAIL', 'n/a', null, err instanceof Error ? err.message : String(err));
    }
  } else {
    record('1a-1d companion isolation', 'SKIP', 'n/a', null, 'pass --companion-url to run live companion 1a->1b->1c->1d isolation');
  }

  // 2a fused search cache + 2b limit alias
  try {
    const q = `site:${siteHost} adapters`;
    const s1 = await mcp.callTool('search', { query: q, maxResults: 5, detail: 'full' });
    const s2 = await mcp.callTool('search', { query: q, maxResults: 5, detail: 'full' });
    const issues2a = [...checkEnvelope('search 2a-1', s1), ...checkEnvelope('search 2a-2', s2)];
    const r2Results = Array.isArray(s2.json?.results) ? s2.json.results : [];
    if (s2.json?.cached !== true || Number(s2.json?.costUsd ?? -1) !== 0) {
      issues2a.push(`cached=${s2.json?.cached} costUsd=${s2.json?.costUsd}`);
    }
    if (!/^cache:[^(]+\(edge-map\+/.test(String(s2.json?.via || ''))) {
      issues2a.push(`via=${s2.json?.via} did not bracket edge-map inside cache`);
    }
    if (r2Results.length < 2) issues2a.push(`expected >=2 results for "${q}", got ${r2Results.length}`);
    if (s1.json?.rerank && Number(s2.json?.rerank?.latencyMs ?? -1) !== 0) {
      issues2a.push(`warm rerank.latencyMs=${s2.json?.rerank?.latencyMs}, want 0`);
    }
    record(
      '2a fused search cache',
      issues2a.length === 0 ? 'PASS' : 'FAIL',
      s2.json?.via,
      s2.json?.durationMs,
      issues2a.length === 0 ? `cached=true, costUsd=0, results=${r2Results.length}, rerankMs=${s2.json?.rerank?.latencyMs ?? 'n/a'}` : issues2a.join('; '),
    );

    const sLimit = await mcp.callTool('search', { query: 'edgefetch mcp tools', limit: 3 });
    const issues2b = checkEnvelope('search 2b', sLimit);
    const limResults = Array.isArray(sLimit.json?.results) ? sLimit.json.results : [];
    if (sLimit.isError || limResults.length > 3) issues2b.push(`isError=${sLimit.isError} results=${limResults.length}`);
    record(
      '2b search limit alias',
      issues2b.length === 0 ? 'PASS' : 'FAIL',
      sLimit.json?.via,
      sLimit.json?.durationMs,
      issues2b.length === 0 ? `returned ${limResults.length} results (<=3)` : issues2b.join('; '),
    );
  } catch (err) {
    record('2a/2b search cache & limit', 'FAIL', 'n/a', null, err instanceof Error ? err.message : String(err));
  }

  // 3a interact click-by-text + 3b native image block
  try {
    const inter = await mcp.callTool('interact', {
      url: 'https://quotes.toscrape.com/js/',
      includeScreenshots: true,
      actions: [{ type: 'observe' }, { type: 'click', text: 'Next' }, { type: 'screenshot' }],
    });
    const issues3a = checkEnvelope('interact 3a', inter);
    const actionShots = Array.isArray(inter.json?.actionScreenshotArtifacts) ? inter.json.actionScreenshotArtifacts : [];
    const legacyShots = Array.isArray(inter.json?.artifacts)
      ? inter.json.artifacts.filter((a) => a?.kind === 'screenshot' || String(a?.mimeType || '').startsWith('image/'))
      : [];
    const shotList = actionShots.length > 0 ? actionShots : legacyShots;
    const mainShotId = typeof inter.json?.screenshotArtifactId === 'string' ? inter.json.screenshotArtifactId : '';
    const shotId = shotList[0]?.artifactId || mainShotId;
    const shotCount = shotList.length + (mainShotId ? 1 : 0);
    if (inter.isError || inter.json?.finalUrl !== 'https://quotes.toscrape.com/js/page/2/' || inter.json?.redirected === true) {
      issues3a.push(`finalUrl=${inter.json?.finalUrl} redirected=${inter.json?.redirected}`);
    }
    if (shotCount !== 1) issues3a.push(`expected 1 screenshot artifact, got ${shotCount}`);
    record(
      '3a interact click-by-text',
      issues3a.length === 0 ? 'PASS' : 'FAIL',
      inter.json?.via,
      inter.json?.durationMs,
      issues3a.length === 0 ? `navigated to /js/page/2/, 1 screenshot artifact` : issues3a.join('; '),
    );

    if (shotId) {
      const img = await mcp.callTool('read_artifact', { artifactId: shotId, format: 'image' });
      const issues3b = checkEnvelope('read_artifact image', img);
      if (img.isError || img.imageBlock?.mimeType !== 'image/png' || !img.imageBlock?.data) {
        issues3b.push(`missing native image/png MCP content block`);
      }
      record(
        '3b native MCP image block',
        issues3b.length === 0 ? 'PASS' : 'FAIL',
        img.json?.via,
        img.json?.durationMs,
        issues3b.length === 0 ? `native image/png block (${img.imageBlock.data.length} b64 chars), 0 _mcpImageData leak` : issues3b.join('; '),
      );
    } else {
      record('3b native MCP image block', 'FAIL', 'hub', null, 'no screenshot artifactId from 3a');
    }
  } catch (err) {
    record('3a/3b interact & image', 'FAIL', 'n/a', null, err instanceof Error ? err.message : String(err));
  }

  // 4a map + 4b NXDOMAIN durationMs
  try {
    const mp = await mcp.callTool('map', { url: normalizedSite, limit: 15 });
    const issues4a = checkEnvelope('map 4a', mp);
    if (mp.isError || mp.json?.truncated !== true || mp.json?.hasMore !== true || Number(mp.json?.discoveredTotal ?? 0) < 20) {
      issues4a.push(`truncated=${mp.json?.truncated} hasMore=${mp.json?.hasMore} discoveredTotal=${mp.json?.discoveredTotal}`);
    }
    record('4a map truncation', issues4a.length === 0 ? 'PASS' : 'FAIL', mp.json?.via, mp.json?.durationMs, issues4a.length === 0 ? `total=${mp.json?.total}, discoveredTotal=${mp.json?.discoveredTotal}` : issues4a.join('; '));

    const nx = await mcp.callTool('fetch_url', { url: 'https://definitely-does-not-exist-ef-eval.invalid/' });
    const issues4b = checkEnvelope('fetch_url nxdomain', nx);
    if (!nx.isError || nx.json?.ok !== false || nx.json?.outcome !== 'dns_not_found' || nx.json?.retryable !== false) {
      issues4b.push(`isError=${nx.isError} ok=${nx.json?.ok} outcome=${nx.json?.outcome} retryable=${nx.json?.retryable}`);
    }
    if (typeof nx.json?.stageTimingsMs?.totalHubMs === 'number' && Number(nx.json?.durationMs) < nx.json.stageTimingsMs.totalHubMs) {
      issues4b.push(`durationMs=${nx.json?.durationMs} < totalHubMs=${nx.json.stageTimingsMs.totalHubMs}`);
    }
    record('4b fetch_url NXDOMAIN', issues4b.length === 0 ? 'PASS' : 'FAIL', nx.json?.via, nx.json?.durationMs, issues4b.length === 0 ? `outcome=dns_not_found, retryable=false, durationMs=${nx.json?.durationMs}` : issues4b.join('; '));
  } catch (err) {
    record('4a/4b map & NXDOMAIN', 'FAIL', 'n/a', null, err instanceof Error ? err.message : String(err));
  }

  const passed = probes.filter((p) => p.status === 'PASS').length;
  const failed = probes.filter((p) => p.status === 'FAIL').length;
  const skipped = probes.filter((p) => p.status === 'SKIP').length;
  return { probes, toolsList, discoveredVersion, passed, failed, skipped };
}

export async function resolveOpenRouterModels({ modelsArg = 'auto', openRouterBase = DEFAULT_OPENROUTER_BASE, fetchImpl = fetch }) {
  if (modelsArg && modelsArg !== 'auto') {
    return modelsArg
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
  }
  const res = await fetchImpl(`${openRouterBase.replace(/\/+$/, '')}/models`, { signal: AbortSignal.timeout(30_000) });
  const raw = await res.text();
  if (!res.ok) throw new Error(`OpenRouter /models HTTP ${res.status}: ${redactSecrets(raw.slice(0, 200))}`);
  let data;
  try {
    data = JSON.parse(raw);
  } catch {
    throw new Error(`OpenRouter /models returned non-JSON body: ${redactSecrets(raw.slice(0, 200))}`);
  }
  const list = Array.isArray(data?.data) ? data.data : [];
  const toolModels = list.filter(
    (m) =>
      typeof m?.id === 'string' &&
      !m.id.includes(':batch') &&
      !(m.architecture?.output_modalities || []).includes('image') &&
      (m.supported_parameters || []).includes('tools'),
  );
  const byId = new Set(toolModels.map((m) => m.id));
  const selected = [];
  for (const spec of PREFERRED_MODELS) {
    const exact = spec.preferred.find((id) => byId.has(id));
    if (exact) {
      selected.push(exact);
      continue;
    }
    const fallback = toolModels.find((m) => m.id.startsWith(spec.prefix));
    if (fallback) selected.push(fallback.id);
  }
  if (selected.length === 0) throw new Error('No tool-capable models found on OpenRouter');
  return selected;
}

function parseToolArgs(rawArgs) {
  if (rawArgs === undefined || rawArgs === null || rawArgs === '') return { ok: true, value: {} };
  if (typeof rawArgs === 'object') {
    if (Array.isArray(rawArgs)) return { ok: false };
    return { ok: true, value: rawArgs };
  }
  if (typeof rawArgs !== 'string') return { ok: false };
  try {
    const parsed = JSON.parse(rawArgs);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return { ok: false };
    return { ok: true, value: parsed };
  } catch {
    return { ok: false };
  }
}

export async function runModelEval({
  baseUrl,
  token,
  openRouterKey,
  openRouterBase = DEFAULT_OPENROUTER_BASE,
  models,
  toolsList,
  expectVersion = '',
  siteUrl = DEFAULT_SITE_URL,
  fetchImpl = fetch,
  retryDelayMs = 1500,
  maxRetries = 2,
}) {
  const secrets = [token, openRouterKey].filter(Boolean);
  const mcp = createMcpClient({ baseUrl, token, fetchImpl, secrets });
  const normalizedSite = siteUrl.endsWith('/') ? siteUrl : `${siteUrl}/`;
  const openapiUrl = `${normalizedSite}openapi.json`;
  const tools = toolsList.map((t) => ({
    type: 'function',
    function: { name: t.name, description: t.description || t.name, parameters: t.inputSchema || { type: 'object', properties: {} } },
  }));

  const tasks = [
    {
      id: 'extractor_and_version',
      prompt: `Use your EdgeFetch tools to: (1) call find_extractors with query "pypi" to get the exact adapter ID, and (2) scrape ${normalizedSite} to check the current EdgeFetch version. Reply concisely with both values.`,
      verify: ({ called, text, toolErrors }) => {
        const names = called.map((c) => c.name);
        const okTools = names.includes('find_extractors') && names.includes('scrape') && toolErrors === 0;
        const okText = text.toLowerCase().includes('pypi-project') && (!expectVersion || text.includes(expectVersion));
        return { ok: okTools && okText, detail: `tools=[${names.join(',')}] errors=${toolErrors}` };
      },
    },
    {
      id: 'paginated_fetch_and_artifact',
      prompt: `Call fetch_url on ${openapiUrl} with maxChars: 600. Then call read_artifact with the returned artifactId starting at offset 600 (limit 300). Reply with the exact info.version string.`,
      verify: ({ called, text, toolErrors }) => {
        const hasFetch = called.some((c) => c.name === 'fetch_url' && Number(c.args?.maxChars) === 600);
        const hasRead = called.some((c) => c.name === 'read_artifact' && Number(c.args?.offset) >= 500);
        const okText = !expectVersion || text.includes(expectVersion);
        return { ok: hasFetch && hasRead && toolErrors === 0 && okText, detail: `fetch=${hasFetch} read=${hasRead} errors=${toolErrors}` };
      },
    },
    {
      id: 'interact_click_by_text',
      prompt: `Use the interact tool on https://quotes.toscrape.com/js/ to click the "Next" link using action {"type":"click","text":"Next"} (you may include observe/scrape steps as needed) and reply with the name of the author of the first quote on page 2.`,
      verify: ({ called, text, toolErrors }) => {
        const clickedByText = called.some(
          (c) =>
            c.name === 'interact' &&
            Array.isArray(c.args?.actions) &&
            c.args.actions.some((a) => a?.type === 'click' && typeof a?.text === 'string' && a.text.toLowerCase().includes('next')),
        );
        const okText = /marilyn\s+monroe/i.test(text);
        return { ok: clickedByText && toolErrors === 0 && okText, detail: `clickByText=${clickedByText} authorFound=${okText} errors=${toolErrors}` };
      },
    },
  ];

  async function postOpenRouter(bodyPayload) {
    let lastStatus = 0;
    let lastRaw = '';
    for (let attempt = 0; attempt <= maxRetries; attempt++) {
      let res;
      try {
        res = await fetchImpl(`${openRouterBase.replace(/\/+$/, '')}/chat/completions`, {
          method: 'POST',
          headers: {
            authorization: `Bearer ${openRouterKey}`,
            'content-type': 'application/json',
            'http-referer': 'https://edgefetch.dev/',
            'x-title': 'EdgeFetch MCP Eval',
          },
          body: JSON.stringify(bodyPayload),
          signal: AbortSignal.timeout(90_000),
        });
      } catch (err) {
        if (attempt < maxRetries) {
          await sleep(retryDelayMs * (attempt + 1));
          continue;
        }
        throw new Error(`OpenRouter network error: ${redactSecrets(err instanceof Error ? err.message : String(err), secrets)}`);
      }
      lastStatus = res.status;
      lastRaw = await res.text();
      if (res.ok) return { ok: true, status: res.status, raw: lastRaw };
      if (RETRYABLE_OR_STATUSES.has(res.status) && attempt < maxRetries) {
        const retryAfterSec = Number(res.headers.get('retry-after') || '0');
        const waitMs =
          Number.isFinite(retryAfterSec) && retryAfterSec > 0
            ? Math.min(retryAfterSec * 1000, 15_000)
            : retryDelayMs * (attempt + 1);
        await sleep(waitMs);
        continue;
      }
      return { ok: false, status: lastStatus, raw: lastRaw };
    }
    return { ok: false, status: lastStatus, raw: lastRaw };
  }

  async function runOneTask(model, task) {
    const messages = [
      { role: 'system', content: 'You are verifying an MCP tool server. Use the provided tools directly without guessing. Keep final answers brief.' },
      { role: 'user', content: task.prompt },
    ];
    const called = [];
    let toolErrors = 0;
    let promptTokens = 0;
    let completionTokens = 0;
    let costUsd = 0;
    const t0 = performance.now();

    const failTask = (detail, extraErr = 0) => ({
      id: task.id,
      ok: false,
      detail: redactSecrets(detail, secrets),
      toolCalls: called.length,
      toolErrors: toolErrors + extraErr,
      tokens: promptTokens + completionTokens,
      costUsd,
      durationMs: Math.round(performance.now() - t0),
    });

    try {
      for (let turn = 0; turn < 6; turn++) {
        const resp = await postOpenRouter({ model, messages, tools, tool_choice: 'auto', temperature: 0, max_tokens: 1024 });
        if (!resp.ok) {
          return failTask(`OpenRouter HTTP ${resp.status}: ${resp.raw.slice(0, 200)}`, 1);
        }
        let data;
        try {
          data = JSON.parse(resp.raw);
        } catch {
          return failTask(`OpenRouter non-JSON response: ${resp.raw.slice(0, 200)}`, 1);
        }
        if (data?.error) {
          const errMsg = typeof data.error === 'string' ? data.error : data.error.message || JSON.stringify(data.error);
          return failTask(`OpenRouter error: ${errMsg}`, 1);
        }
        promptTokens += Number(data?.usage?.prompt_tokens ?? 0);
        completionTokens += Number(data?.usage?.completion_tokens ?? 0);
        costUsd += Number(data?.usage?.cost ?? 0);
        const msg = data?.choices?.[0]?.message;
        if (!msg) return failTask('OpenRouter returned empty choices', 1);
        messages.push(msg);

        const tcs = Array.isArray(msg.tool_calls) ? msg.tool_calls : [];
        if (tcs.length === 0) {
          const text = typeof msg.content === 'string' ? msg.content : JSON.stringify(msg.content ?? '');
          const verdict = task.verify({ called, text, toolErrors });
          return {
            id: task.id,
            ok: verdict.ok,
            detail: redactSecrets(verdict.detail, secrets),
            toolCalls: called.length,
            toolErrors,
            tokens: promptTokens + completionTokens,
            costUsd,
            durationMs: Math.round(performance.now() - t0),
          };
        }

        for (const tc of tcs) {
          const fnName = typeof tc?.function?.name === 'string' ? tc.function.name.trim() : '';
          if (!fnName) {
            toolErrors++;
            messages.push({ role: 'tool', tool_call_id: tc?.id || 'missing', content: JSON.stringify({ error: 'missing_tool_name' }) });
            continue;
          }
          const parsedArgs = parseToolArgs(tc?.function?.arguments);
          if (!parsedArgs.ok) {
            toolErrors++;
            messages.push({ role: 'tool', tool_call_id: tc.id, content: JSON.stringify({ error: 'invalid_json_arguments' }) });
            continue;
          }
          called.push({ name: fnName, args: parsedArgs.value });
          try {
            const out = await mcp.callTool(fnName, parsedArgs.value);
            if (out.isError) toolErrors++;
            const toolContent =
              out.text.trim().length > 0
                ? out.text.slice(0, 16_000)
                : out.imageBlock
                  ? JSON.stringify({ image: true, mimeType: out.imageBlock.mimeType })
                  : '{}';
            messages.push({ role: 'tool', tool_call_id: tc.id, content: toolContent });
          } catch (err) {
            toolErrors++;
            const safeMsg = redactSecrets(err instanceof Error ? err.message : String(err), secrets);
            messages.push({ role: 'tool', tool_call_id: tc.id, content: JSON.stringify({ error: safeMsg }) });
          }
        }
      }
      return failTask('max turns exceeded without final answer');
    } catch (err) {
      return failTask(err instanceof Error ? err.message : String(err), 1);
    }
  }

  const results = await Promise.all(
    models.map(async (model) => {
      const taskResults = [];
      for (const task of tasks) {
        taskResults.push(await runOneTask(model, task));
      }
      return {
        model,
        passed: taskResults.filter((t) => t.ok).length,
        total: taskResults.length,
        toolCalls: taskResults.reduce((s, t) => s + t.toolCalls, 0),
        toolErrors: taskResults.reduce((s, t) => s + t.toolErrors, 0),
        tokens: taskResults.reduce((s, t) => s + t.tokens, 0),
        costUsd: Number(taskResults.reduce((s, t) => s + t.costUsd, 0).toFixed(5)),
        durationMs: taskResults.reduce((s, t) => s + t.durationMs, 0),
        tasks: taskResults,
      };
    }),
  );

  return {
    models: results,
    passedModels: results.filter((m) => m.passed === m.total).length,
    totalModels: results.length,
  };
}

function parseArgs(argv) {
  const getFlag = (name) => {
    const i = argv.indexOf(name);
    return i >= 0 && i + 1 < argv.length ? argv[i + 1] : '';
  };
  return {
    url: getFlag('--url'),
    expectVersion: getFlag('--expect-version'),
    siteUrl: getFlag('--site-url') || DEFAULT_SITE_URL,
    companionUrl: getFlag('--companion-url'),
    models: getFlag('--models') || 'auto',
    out: getFlag('--out'),
    contractsOnly: argv.includes('--contracts-only'),
    llmOnly: argv.includes('--llm-only'),
    help: argv.includes('-h') || argv.includes('--help'),
  };
}

function escapeCell(value) {
  return String(value ?? '')
    .replace(/\r?\n/g, ' ')
    .replace(/\|/g, '\\|');
}

export function formatMarkdownReport(contractReport, llmReport, secrets = []) {
  const lines = [];
  if (contractReport) {
    lines.push('## Phase 1 — Deterministic MCP Contract & State-Transition Scorecard', '');
    lines.push('| Probe | Result | `via` | `durationMs` | Evidence |');
    lines.push('| --- | --- | --- | ---: | --- |');
    for (const p of contractReport.probes) {
      lines.push(`| ${escapeCell(p.id)} | **${escapeCell(p.status)}** | \`${escapeCell(p.via)}\` | ${p.durationMs ?? 'n/a'} | ${escapeCell(p.evidence)} |`);
    }
    lines.push('', `Summary: **${contractReport.passed} passed, ${contractReport.failed} failed, ${contractReport.skipped} skipped**.`, '');
  }
  if (llmReport) {
    lines.push('## Phase 2 — Multi-Model OpenRouter Agentic MCP Scorecard', '');
    lines.push('| Model | Tasks | Tool Calls | Tool Errors | Tokens | Cost USD | Latency (ms) | Details |');
    lines.push('| --- | --- | ---: | ---: | ---: | ---: | ---: | --- |');
    for (const m of llmReport.models) {
      const detail = m.tasks.map((t) => `${t.id}:${t.ok ? 'PASS' : `FAIL(${t.detail})`}`).join('; ');
      lines.push(`| \`${escapeCell(m.model)}\` | **${m.passed}/${m.total}** | ${m.toolCalls} | ${m.toolErrors} | ${m.tokens} | $${m.costUsd.toFixed(4)} | ${m.durationMs} | ${escapeCell(detail)} |`);
    }
    lines.push('', `Summary: **${llmReport.passedModels}/${llmReport.totalModels} models passed all tasks**.`, '');
  }
  return redactSecrets(lines.join('\n'), secrets);
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  if (opts.help) {
    console.log(
      'Usage: node bench/mcp-eval.mjs [--url <hub-url>] [--expect-version <semver>] [--companion-url <url>] [--site-url <url>] [--contracts-only | --llm-only] [--models auto|csv] [--out <file.json>]',
    );
    return;
  }
  const cfg = loadEnvConfig();
  const secrets = [cfg.token, cfg.openRouterKey].filter(Boolean);
  const baseUrl = opts.url || cfg.baseUrl;
  const companionUrl = opts.companionUrl || cfg.companionUrl;
  if (!cfg.token) {
    console.error('Missing EDGEFETCH_TOKEN / EDGEFETCH_API_KEY / CALLER_TOKEN in env or bench/compare/.env');
    process.exit(2);
  }

  let contractReport = null;
  let toolsList = [];
  let expectVersion = opts.expectVersion;

  if (!opts.llmOnly) {
    contractReport = await runContractSuite({
      baseUrl,
      token: cfg.token,
      expectVersion,
      siteUrl: opts.siteUrl,
      companionUrl,
    });
    toolsList = contractReport.toolsList;
    if (!expectVersion) expectVersion = contractReport.discoveredVersion;
  } else {
    const mcp = createMcpClient({ baseUrl, token: cfg.token, secrets });
    const init = await mcp.rpc('initialize', {
      protocolVersion: '2025-11-25',
      capabilities: {},
      clientInfo: { name: 'edgefetch-mcp-eval', version: '1.0.0' },
    });
    if (!expectVersion && init.result?.serverInfo?.version) {
      expectVersion = init.result.serverInfo.version;
    }
    const list = await mcp.rpc('tools/list');
    toolsList = Array.isArray(list.result?.tools) ? list.result.tools : [];
  }

  let llmReport = null;
  let phase2Aborted = false;
  if (!opts.contractsOnly) {
    if (!cfg.openRouterKey) {
      console.error('OPENROUTER_API_KEY not set; skipping Phase 2 multi-model LLM eval (use --contracts-only to silence).');
    } else if (toolsList.length === 0) {
      phase2Aborted = true;
      console.error('Skipping Phase 2 OpenRouter eval: MCP tools/list returned 0 tools.');
    } else {
      const models = await resolveOpenRouterModels({ modelsArg: opts.models, openRouterBase: cfg.openRouterBase });
      llmReport = await runModelEval({
        baseUrl,
        token: cfg.token,
        openRouterKey: cfg.openRouterKey,
        openRouterBase: cfg.openRouterBase,
        models,
        toolsList,
        expectVersion,
        siteUrl: opts.siteUrl,
      });
    }
  }

  console.log(formatMarkdownReport(contractReport, llmReport, secrets));
  if (opts.out) {
    mkdirSync(dirname(opts.out), { recursive: true });
    const serialized = redactSecrets(JSON.stringify({ generatedAt: new Date().toISOString(), contractReport, llmReport }, null, 2), secrets);
    writeFileSync(opts.out, serialized);
  }
  const contractFail = (contractReport?.failed ?? 0) > 0;
  const llmFail = phase2Aborted || (llmReport ? llmReport.passedModels < llmReport.totalModels : false);
  if (contractFail || llmFail) process.exit(1);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const cfg = loadEnvConfig();
  const secrets = [cfg.token, cfg.openRouterKey].filter(Boolean);
  main().catch((err) => {
    console.error(redactSecrets(err instanceof Error ? err.message : String(err), secrets));
    process.exit(1);
  });
}
