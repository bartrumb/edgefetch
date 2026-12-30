#!/usr/bin/env node
// Dual-runtime (Direct Go Binary + EdgeFetch Cloud) full-feature MCP contract verifier
// and multi-model OpenRouter tool-use benchmark harness.
//
//   node bench/mcp-eval.mjs [--target cloud|go|both] [--bin <edgefetch-binary>]
//                           [--url https://your-hub.example.com] [--expect-version <semver>]
//                           [--companion-url https://your-docs.example.com/page/]
//                           [--contracts-only | --llm-only] [--models auto|csv] [--out report.json]
//
// Reads credentials from environment variables (EDGEFETCH_URL / EDGEFETCH_BASE_URL,
// EDGEFETCH_TOKEN / EDGEFETCH_API_KEY / CALLER_TOKEN, OPENROUTER_API_KEY, EDGEFETCH_EVAL_COMPANION_URL)
// or bench/compare/.env (gitignored). Secrets are redacted and never printed.

import { execFile, spawn, spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import net from 'node:net';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = resolve(HERE, '..');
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

export function checkPortableSchema(node, path = '$', issues = []) {
  if (!node || typeof node !== 'object' || Array.isArray(node)) return issues;
  if (Array.isArray(node.type)) issues.push(`${path}: JSON Schema type array`);
  for (const forbidden of ['$ref', '$defs', 'oneOf', 'not']) {
    if (node[forbidden] !== undefined) issues.push(`${path}: forbidden ${forbidden}`);
  }
  if (node.type === 'array' && (!node.items || typeof node.items !== 'object')) {
    issues.push(`${path}: array missing items`);
  }
  if (Array.isArray(node.required)) {
    const props = node.properties && typeof node.properties === 'object' ? node.properties : {};
    for (const reqKey of node.required) {
      if (typeof reqKey !== 'string' || !(reqKey in props)) {
        issues.push(`${path}: required "${String(reqKey)}" missing from properties`);
      }
    }
  }
  if (node.properties && typeof node.properties === 'object') {
    for (const [k, v] of Object.entries(node.properties)) {
      checkPortableSchema(v, `${path}.properties.${k}`, issues);
    }
  }
  if (node.items) checkPortableSchema(node.items, `${path}.items`, issues);
  if (Array.isArray(node.anyOf)) {
    node.anyOf.forEach((b, i) => checkPortableSchema(b, `${path}.anyOf[${i}]`, issues));
  }
  return issues;
}

function unwrapUntrustedJson(text) {
  let raw = String(text ?? '').trim();
  let untrustedWrapped = false;
  const m = /^<untrusted[^>]*>\s*([\s\S]*?)\s*<\/untrusted[^>]*>$/.exec(raw);
  if (m) {
    untrustedWrapped = true;
    raw = m[1].trim();
    const fence = /^```[a-z]*\r?\n([\s\S]*?)\r?\n```$/.exec(raw);
    if (fence) raw = fence[1].trim();
  }
  let parsed = null;
  if (raw) {
    try {
      parsed = JSON.parse(raw);
    } catch {}
  }
  return { untrustedWrapped, parsed };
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
        signal: AbortSignal.timeout(120_000),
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
    const text = textBlock?.text ?? '';
    const { untrustedWrapped, parsed } = unwrapUntrustedJson(text);
    return {
      isError: result?.isError === true,
      content,
      text,
      untrustedWrapped,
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

function execFileAsync(cmd, args, opts = {}) {
  return new Promise((resolvePromise) => {
    const t0 = performance.now();
    execFile(cmd, args, { timeout: 60_000, maxBuffer: 8 * 1024 * 1024, ...opts }, (err, stdout, stderr) => {
      resolvePromise({
        code: err ? (typeof err.code === 'number' ? err.code : 1) : 0,
        stdout: String(stdout ?? ''),
        stderr: String(stderr ?? ''),
        error: err ? err.message : '',
        elapsedMs: Math.round(performance.now() - t0),
      });
    });
  });
}

function toWslPath(winPath) {
  const m = /^([A-Za-z]):[\\/](.*)$/.exec(winPath);
  if (!m) return winPath.replace(/\\/g, '/');
  return `/mnt/${m[1].toLowerCase()}/${m[2].replace(/\\/g, '/')}`;
}

export function buildOrResolveGoBinary({ binArg = '', repoRoot = REPO_ROOT } = {}) {
  if (binArg) {
    return { binPath: resolve(binArg), cleanup: () => {} };
  }
  let version = '0.0.0-dev';
  try {
    const pkg = JSON.parse(readFileSync(join(repoRoot, 'hub', 'package.json'), 'utf8'));
    if (typeof pkg.version === 'string' && pkg.version) version = pkg.version;
  } catch {}
  const dir = mkdtempSync(join(tmpdir(), 'edgefetch-eval-bin-'));
  const isWin = process.platform === 'win32';
  const binPath = join(dir, isWin ? 'edgefetch.exe' : 'edgefetch');
  const ldflags = `-s -w -X github.com/bartrumb/edgefetch/v2/internal/agent.Version=${version}`;

  const directGo = spawnSync('go', ['version'], { stdio: 'ignore' });
  if (directGo.status === 0) {
    const built = spawnSync('go', ['build', '-ldflags', ldflags, '-o', binPath, './cmd/edgefetch'], {
      cwd: repoRoot,
      encoding: 'utf8',
    });
    if (built.status !== 0) {
      rmSync(dir, { recursive: true, force: true });
      throw new Error(`go build failed: ${(built.stderr || built.stdout || '').slice(0, 400)}`);
    }
    return { binPath, cleanup: () => rmSync(dir, { recursive: true, force: true }) };
  }

  if (isWin) {
    const wslRoot = toWslPath(repoRoot);
    const wslOut = toWslPath(binPath);
    const script = 'cd "$1" && GOOS=windows GOARCH=amd64 go build -ldflags "$2" -o "$3" ./cmd/edgefetch';
    const built = spawnSync('wsl', ['bash', '-lc', script, '_', wslRoot, ldflags, wslOut], { encoding: 'utf8' });
    if (built.status !== 0) {
      rmSync(dir, { recursive: true, force: true });
      throw new Error(`wsl go build failed: ${(built.stderr || built.stdout || '').slice(0, 400)}`);
    }
    return { binPath, cleanup: () => rmSync(dir, { recursive: true, force: true }) };
  }

  rmSync(dir, { recursive: true, force: true });
  throw new Error('go binary not found on PATH; pass --bin <path-to-edgefetch> or install Go');
}

function getFreeLoopbackPort() {
  return new Promise((resolvePromise, reject) => {
    const srv = net.createServer();
    srv.listen(0, '127.0.0.1', () => {
      const addr = srv.address();
      const port = typeof addr === 'object' && addr ? addr.port : 0;
      srv.close((err) => (err ? reject(err) : resolvePromise(port)));
    });
    srv.on('error', reject);
  });
}

export async function startLocalGoHub({ binPath, openRouterKey = '', fetchImpl = fetch }) {
  const port = await getFreeLoopbackPort();
  const dataDir = mkdtempSync(join(tmpdir(), 'edgefetch-eval-gohub-'));
  const token = randomBytes(20).toString('hex');
  const env = {
    ...process.env,
    EDGEFETCH_CALLER_TOKEN: token,
    EDGEFETCH_DATA_DIR: dataDir,
    EDGEFETCH_DISABLE_UPDATE_CHECK: '1',
    SEC_CONTACT: 'bot@edgefetch.dev',
    ...(openRouterKey ? { OPENROUTER_API_KEY: openRouterKey } : {}),
  };
  const child = spawn(binPath, ['--mode=hub', `--addr=127.0.0.1:${port}`], {
    env,
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let logTail = '';
  const appendLog = (chunk) => {
    logTail = (logTail + String(chunk)).slice(-2000);
  };
  child.stdout?.on('data', appendLog);
  child.stderr?.on('data', appendLog);

  const baseUrl = `http://127.0.0.1:${port}`;
  let ready = false;
  for (let i = 0; i < 60; i++) {
    if (child.exitCode !== null) break;
    try {
      const res = await fetchImpl(`${baseUrl}/health`, { signal: AbortSignal.timeout(2000) });
      if (res.ok) {
        ready = true;
        break;
      }
    } catch {}
    await sleep(250);
  }
  if (!ready) {
    try {
      child.kill();
    } catch {}
    try {
      rmSync(dataDir, { recursive: true, force: true });
    } catch {}
    throw new Error(`Local Go hub failed to start on ${baseUrl}: ${redactSecrets(logTail, [token, openRouterKey])}`);
  }

  return {
    baseUrl,
    token,
    stop: async () => {
      if (child.exitCode === null) {
        await new Promise((done) => {
          const timer = setTimeout(() => {
            try {
              child.kill('SIGKILL');
            } catch {}
            done();
          }, 3000);
          child.once('exit', () => {
            clearTimeout(timer);
            done();
          });
          try {
            child.kill();
          } catch {
            clearTimeout(timer);
            done();
          }
        });
      }
      try {
        rmSync(dataDir, { recursive: true, force: true });
      } catch {}
    },
  };
}

function createStdioMcpSession(binPath, extraArgs = ['mcp']) {
  const child = spawn(binPath, extraArgs, { stdio: ['pipe', 'pipe', 'pipe'] });
  let nextId = 1;
  let buf = '';
  let nonJsonLines = 0;
  const pending = new Map();

  child.stdout.setEncoding('utf8');
  child.stdout.on('data', (chunk) => {
    buf += chunk;
    let idx;
    while ((idx = buf.indexOf('\n')) >= 0) {
      const line = buf.slice(0, idx).trim();
      buf = buf.slice(idx + 1);
      if (!line) continue;
      let msg;
      try {
        msg = JSON.parse(line);
      } catch {
        nonJsonLines++;
        continue;
      }
      const waiter = pending.get(msg.id);
      if (waiter) {
        pending.delete(msg.id);
        clearTimeout(waiter.timer);
        waiter.resolve(msg);
      }
    }
  });

  child.once('exit', (code, signal) => {
    for (const [id, waiter] of pending) {
      pending.delete(id);
      clearTimeout(waiter.timer);
      waiter.reject(new Error(`stdio MCP process exited early (code=${code}, signal=${signal})`));
    }
  });

  const rpc = (method, params) =>
    new Promise((resolvePromise, reject) => {
      if (child.exitCode !== null) {
        reject(new Error(`stdio MCP process already exited (code=${child.exitCode})`));
        return;
      }
      const id = nextId++;
      const t0 = performance.now();
      const timer = setTimeout(() => {
        pending.delete(id);
        reject(new Error(`stdio MCP ${method} timed out`));
      }, 60_000);
      pending.set(id, {
        timer,
        reject,
        resolve: (msg) => {
          if (msg.error) reject(new Error(`stdio MCP ${method} error: ${JSON.stringify(msg.error)}`));
          else resolvePromise({ result: msg.result, elapsedMs: Math.round(performance.now() - t0) });
        },
      });
      child.stdin.write(JSON.stringify({ jsonrpc: '2.0', id, method, ...(params ? { params } : {}) }) + '\n');
    });

  const callTool = async (name, args = {}) => {
    const { result, elapsedMs } = await rpc('tools/call', { name, arguments: args });
    const content = Array.isArray(result?.content) ? result.content : [];
    const text = content.find((b) => b?.type === 'text')?.text ?? '';
    const { parsed } = unwrapUntrustedJson(text);
    return { isError: result?.isError === true, text, json: parsed, elapsedMs };
  };

  const close = () =>
    new Promise((done) => {
      try {
        child.stdin.end();
      } catch {}
      if (child.exitCode !== null) {
        done();
        return;
      }
      const timer = setTimeout(() => {
        try {
          child.kill();
        } catch {}
        done();
      }, 2000);
      child.once('exit', () => {
        clearTimeout(timer);
        done();
      });
    });

  return { rpc, callTool, close, getNonJsonLines: () => nonJsonLines };
}

export async function runGoDirectSuite({ binPath, expectVersion = '', siteUrl = DEFAULT_SITE_URL, secrets = [] }) {
  const normalizedSite = siteUrl.endsWith('/') ? siteUrl : `${siteUrl}/`;
  const probes = [];
  const record = (id, status, via, durationMs, evidence) => {
    probes.push({ id, status, via, durationMs: durationMs ?? null, evidence: redactSecrets(evidence, secrets) });
  };

  // G1: version + doctor --json
  try {
    const ver = await execFileAsync(binPath, ['version']);
    const doc = await execFileAsync(binPath, ['doctor', '--json']);
    const issues = [];
    if (ver.code !== 0) issues.push(`version exit=${ver.code}`);
    if (expectVersion && !ver.stdout.includes(expectVersion)) issues.push(`version output missing ${expectVersion}: ${ver.stdout.trim()}`);
    let docJson = null;
    try {
      docJson = JSON.parse(doc.stdout);
    } catch {
      issues.push('doctor --json returned non-JSON');
    }
    if (!docJson || typeof docJson !== 'object') issues.push('doctor payload missing');
    record(
      'G1 CLI version & doctor',
      issues.length === 0 ? 'PASS' : 'FAIL',
      'go-cli',
      ver.elapsedMs + doc.elapsedMs,
      issues.length === 0 ? `${ver.stdout.trim().split('\n')[0]}; doctor JSON OK` : issues.join('; '),
    );
  } catch (err) {
    record('G1 CLI version & doctor', 'FAIL', 'go-cli', null, err instanceof Error ? err.message : String(err));
  }

  // G2: adapter-where
  try {
    const aw = await execFileAsync(binPath, ['adapter-where', 'https://crates.io/crates/serde']);
    const ok = aw.code === 0 && aw.stdout.toLowerCase().includes('crates-io');
    record(
      'G2 CLI adapter-where',
      ok ? 'PASS' : 'FAIL',
      'go-cli',
      aw.elapsedMs,
      ok ? `matched crates-io` : `exit=${aw.code} out=${aw.stdout.trim().slice(0, 120)}`,
    );
  } catch (err) {
    record('G2 CLI adapter-where', 'FAIL', 'go-cli', null, err instanceof Error ? err.message : String(err));
  }

  // G3: CLI scrape crates.io adapter
  try {
    const sc = await execFileAsync(binPath, ['scrape', 'https://crates.io/crates/serde', '--json']);
    const issues = [];
    if (sc.code !== 0) issues.push(`exit=${sc.code}`);
    let parsed = null;
    try {
      parsed = JSON.parse(sc.stdout);
    } catch {
      issues.push('scrape --json returned non-JSON');
    }
    const md = String(parsed?.markdown || '');
    const isOk = parsed?.ok === true || parsed?.outcome === 'ok';
    if (!parsed || !isOk) issues.push(`ok=${parsed?.ok} outcome=${parsed?.outcome}`);
    if (parsed?.extractorId !== 'crates-io') issues.push(`extractorId=${parsed?.extractorId}, want crates-io`);
    if (!/mit/i.test(md)) issues.push('markdown missing MIT license');
    record(
      'G3 CLI scrape adapter (crates.io)',
      issues.length === 0 ? 'PASS' : 'FAIL',
      'go-cli',
      sc.elapsedMs,
      issues.length === 0 ? `extractorId=crates-io, words=${parsed.wordCount ?? md.split(/\s+/).length}` : issues.join('; '),
    );
  } catch (err) {
    record('G3 CLI scrape adapter (crates.io)', 'FAIL', 'go-cli', null, err instanceof Error ? err.message : String(err));
  }

  // G4: CLI scrape RSS/XML feed
  try {
    const rss = await execFileAsync(binPath, ['scrape', 'https://www.rfc-editor.org/rfcrss.xml', '--json']);
    const issues = [];
    if (rss.code !== 0) issues.push(`exit=${rss.code}`);
    let parsed = null;
    try {
      parsed = JSON.parse(rss.stdout);
    } catch {
      issues.push('scrape RSS returned non-JSON');
    }
    const rssOk = parsed?.ok === true || parsed?.outcome === 'ok';
    if (!parsed || !rssOk || !String(parsed.markdown || '').includes('RFC')) {
      issues.push(`ok=${parsed?.ok} outcome=${parsed?.outcome} missing RFC feed items`);
    }
    record(
      'G4 CLI scrape RSS/XML feed',
      issues.length === 0 ? 'PASS' : 'FAIL',
      'go-cli',
      rss.elapsedMs,
      issues.length === 0 ? `sourceUsed=${parsed.sourceUsed ?? 'document'}, contentType=${parsed.contentType}` : issues.join('; '),
    );
  } catch (err) {
    record('G4 CLI scrape RSS/XML feed', 'FAIL', 'go-cli', null, err instanceof Error ? err.message : String(err));
  }

  // G5-G7: edgefetch mcp stdio session
  const stdio = createStdioMcpSession(binPath);
  try {
    const ping = await stdio.rpc('ping');
    const init = await stdio.rpc('initialize', { protocolVersion: '2025-11-25', capabilities: {}, clientInfo: { name: 'eval', version: '1.0' } });
    const list = await stdio.rpc('tools/list');
    const tools = Array.isArray(list.result?.tools) ? list.result.tools : [];
    const names = tools.map((t) => t.name).sort();
    const schemaIssues = [];
    for (const t of tools) checkPortableSchema(t.inputSchema, t.name, schemaIssues);
    const issues5 = [...schemaIssues];
    if (init.result?.serverInfo?.name !== 'edgefetch-local') issues5.push(`serverInfo.name=${init.result?.serverInfo?.name}`);
    if (names.join(',') !== 'doctor,extract,fetch_batch,fetch_url,map,read_artifact,scrape,search_artifact') issues5.push(`tools=${names.join(',')}`);
    if (stdio.getNonJsonLines() !== 0) issues5.push(`stdout had ${stdio.getNonJsonLines()} non-JSON lines`);
    record(
      'G5 stdio MCP init & 8 tools',
      issues5.length === 0 ? 'PASS' : 'FAIL',
      'go-stdio',
      ping.elapsedMs + init.elapsedMs + list.elapsedMs,
      issues5.length === 0 ? `server=edgefetch-local, 8 portable schemas, 0 stdout noise` : issues5.join('; '),
    );

    const docRes = await stdio.callTool('doctor', {});
    const mapRes = await stdio.callTool('map', { url: normalizedSite, limit: 10 });
    const issues6 = [];
    if (docRes.isError || !docRes.json) issues6.push('stdio doctor failed');
    const mapCount = Number(mapRes.json?.total ?? mapRes.json?.urls?.length ?? mapRes.json?.links?.length ?? 0);
    if (mapRes.isError || mapCount < 5) issues6.push(`stdio map isError=${mapRes.isError} count=${mapCount}`);
    record(
      'G6 stdio MCP doctor & map',
      issues6.length === 0 ? 'PASS' : 'FAIL',
      'go-stdio',
      docRes.elapsedMs + mapRes.elapsedMs,
      issues6.length === 0 ? `doctor OK; map returned ${mapCount} URLs` : issues6.join('; '),
    );

    const batchRes = await stdio.callTool('fetch_batch', {
      urls: [`${normalizedSite}robots.txt`, `${normalizedSite}llms.txt`],
      includeBody: true,
    });
    const scRes = await stdio.callTool('scrape', {
      url: `${normalizedSite}concepts/politeness/`,
      query: 'robots.txt Crawl-delay',
      maxChars: 1200,
    });
    const issues7 = [];
    const batchItems = Array.isArray(batchRes.json?.results) ? batchRes.json.results : [];
    if (batchRes.isError || batchItems.length !== 2) issues7.push(`stdio fetch_batch isError=${batchRes.isError} len=${batchItems.length}`);
    if (scRes.isError || scRes.text.length < 40) issues7.push(`stdio scrape isError=${scRes.isError} len=${scRes.text.length}`);
    record(
      'G7 stdio MCP batch & BM25 scrape',
      issues7.length === 0 ? 'PASS' : 'FAIL',
      'go-stdio',
      batchRes.elapsedMs + scRes.elapsedMs,
      issues7.length === 0 ? `fetch_batch 2/2 OK; politeness scrape ${scRes.text.length} chars` : issues7.join('; '),
    );
  } catch (err) {
    record('G5-G7 stdio MCP', 'FAIL', 'go-stdio', null, err instanceof Error ? err.message : String(err));
  } finally {
    await stdio.close();
  }

  return {
    probes,
    passed: probes.filter((p) => p.status === 'PASS').length,
    failed: probes.filter((p) => p.status === 'FAIL').length,
    skipped: probes.filter((p) => p.status === 'SKIP').length,
  };
}

export async function runContractSuite({
  baseUrl,
  token,
  expectVersion = '',
  siteUrl = DEFAULT_SITE_URL,
  companionUrl = '',
  runtime = 'cloud',
  openRouterKey = '',
  openRouterBase = DEFAULT_OPENROUTER_BASE,
  politenessDelayMs = 1650,
  fetchImpl = fetch,
}) {
  const secrets = [token, openRouterKey].filter(Boolean);
  const mcp = createMcpClient({ baseUrl, token, fetchImpl, secrets });
  const normalizedSite = siteUrl.endsWith('/') ? siteUrl : `${siteUrl}/`;
  const siteHost = new URL(normalizedSite).hostname;
  const probes = [];
  let toolsList = [];
  let discoveredVersion = expectVersion;

  const record = (id, status, via, durationMs, evidence) => {
    probes.push({ id, status, via: via ?? 'n/a', durationMs: durationMs ?? null, evidence: redactSecrets(evidence, secrets) });
  };

  // 0.0 initialize & tools/list + strict portable JSON Schema audit
  try {
    const init = await mcp.rpc('initialize', {
      protocolVersion: '2025-11-25',
      capabilities: {},
      clientInfo: { name: 'edgefetch-mcp-eval', version: '2.0.0' },
    });
    const list = await mcp.rpc('tools/list');
    toolsList = Array.isArray(list.result?.tools) ? list.result.tools : [];
    const srvVer = init.result?.serverInfo?.version || '';
    if (!discoveredVersion && srvVer) discoveredVersion = srvVer;
    const issues = [];
    if (toolsList.length !== 20) issues.push(`expected 20 tools, got ${toolsList.length}`);
    for (const t of toolsList) checkPortableSchema(t.inputSchema, t.name, issues);
    if (expectVersion && srvVer !== expectVersion) issues.push(`serverInfo.version=${srvVer}, want ${expectVersion}`);
    record(
      '0.0 init & 20 portable schemas',
      issues.length === 0 ? 'PASS' : 'FAIL',
      'hub',
      init.elapsedMs + list.elapsedMs,
      issues.length === 0 ? `serverVersion=${srvVer}, tools=${toolsList.length}, 0 schema violations` : issues.slice(0, 4).join('; '),
    );
  } catch (err) {
    record('0.0 init & 20 portable schemas', 'FAIL', 'hub', null, err instanceof Error ? err.message : String(err));
  }

  // 0.1 list_agents
  try {
    const r = await mcp.callTool('list_agents', {});
    const issues = checkEnvelope('list_agents', r);
    const agents = Array.isArray(r.json?.agents) ? r.json.agents : [];
    const connected = Number(r.json?.connected ?? 0);
    if (r.isError) issues.push('isError=true');
    if (runtime === 'cloud' && connected < 1) issues.push(`connected=${connected}`);
    if (r.json?.via !== 'hub') issues.push(`via=${r.json?.via}, want hub`);
    if (expectVersion && runtime === 'cloud') {
      const outdated = agents.filter((a) => a?.version !== expectVersion).map((a) => `${a?.siteId ?? '?'}:${a?.version ?? '?'}`);
      if (outdated.length > 0) issues.push(`nodes not on ${expectVersion}: ${outdated.join(', ')}`);
    }
    record(
      '0.1 fleet list_agents',
      issues.length === 0 ? 'PASS' : 'FAIL',
      r.json?.via,
      r.json?.durationMs,
      issues.length === 0 ? `connected=${connected}, mode=${runtime}${agents.length ? ` (${agents.map((a) => a?.version).join(',')})` : ' (local fallback)'}` : issues.join('; '),
    );
  } catch (err) {
    record('0.1 fleet list_agents', 'FAIL', 'hub', null, err instanceof Error ? err.message : String(err));
  }

  // 0.2 4-way parallel burst (scrape + find_extractors SEC 10-K + fetch_url + fetch_batch includeBody:false)
  let openapiArtifactId = '';
  let openapiPreview = '';
  let openapiNextOffset = 600;
  try {
    const openapiUrl = `${normalizedSite}openapi.json`;
    const [scrapeRes, extRes, fetchRes, batchRes] = await Promise.all([
      mcp.callTool('scrape', { url: normalizedSite }),
      mcp.callTool('find_extractors', { query: 'SEC 10-K', limit: 5 }),
      mcp.callTool('fetch_url', { url: openapiUrl, maxChars: 600 }),
      mcp.callTool('fetch_batch', { urls: [`${normalizedSite}robots.txt`, `${normalizedSite}llms.txt`], includeBody: false }),
    ]);
    const issues = [
      ...checkEnvelope('scrape', scrapeRes),
      ...checkEnvelope('find_extractors', extRes),
      ...checkEnvelope('fetch_url', fetchRes),
      ...checkEnvelope('fetch_batch', batchRes),
    ];
    if (scrapeRes.isError || scrapeRes.json?.ok !== true) issues.push('homepage scrape failed');
    if (expectVersion && !String(scrapeRes.json?.markdown || '').includes(expectVersion)) {
      issues.push(`homepage markdown missing ${expectVersion}`);
    }
    const matches = Array.isArray(extRes.json?.matches) ? extRes.json.matches : [];
    const topExt = String(matches[0]?.id || '');
    const badSubstr = matches.some((m) => String(m?.id || '').includes('restaurant'));
    if (extRes.json?.via !== 'hub' || !topExt.startsWith('sec-') || badSubstr) {
      issues.push(`find_extractors("SEC 10-K") top=${topExt} badSubstr=${badSubstr}`);
    }
    const fetchedItem = Array.isArray(fetchRes.json?.results) ? fetchRes.json.results[0] : null;
    openapiArtifactId = fetchedItem?.artifactId || fetchRes.json?.artifactId || '';
    openapiPreview = String(fetchedItem?.body || '');
    openapiNextOffset = Number(fetchedItem?.nextOffset ?? fetchRes.json?.nextCall?.arguments?.offset ?? openapiPreview.length);
    if (fetchRes.isError || fetchRes.json?.originStatus !== 200 || !openapiArtifactId || !fetchRes.json?.etag) {
      issues.push(`fetch_url status=${fetchRes.json?.originStatus} etag=${Boolean(fetchRes.json?.etag)} art=${Boolean(openapiArtifactId)}`);
    }
    const batchItems = Array.isArray(batchRes.json?.results) ? batchRes.json.results : [];
    const batchOk =
      !batchRes.isError &&
      batchItems.length === 2 &&
      batchItems.every((it) => it?.bodyOmitted === true && it?.hasMore === true && typeof it?.artifactId === 'string');
    if (!batchOk) issues.push(`fetch_batch(includeBody:false) items=${batchItems.length} bodyOmitted/hasMore mismatch`);
    record(
      '0.2 4-way burst & fetch_batch',
      issues.length === 0 ? 'PASS' : 'FAIL',
      `${scrapeRes.json?.via}/${extRes.json?.via}/${fetchRes.json?.via}`,
      fetchRes.json?.durationMs,
      issues.length === 0 ? `0 auth errors; SEC top=${topExt}; fetch_batch 2/2 bodyOmitted+hasMore` : issues.join('; '),
    );
  } catch (err) {
    record('0.2 4-way burst & fetch_batch', 'FAIL', 'hub', null, err instanceof Error ? err.message : String(err));
  }

  // 0.3 read_artifact seam + clamp/fallback + search_artifact pagination
  try {
    if (!openapiArtifactId) {
      record('0.3 artifact seam, clamp & search', 'FAIL', 'hub', null, 'no artifactId from 0.2');
    } else {
      const [contRes, straddleRes, clampRes, sPage1] = await Promise.all([
        mcp.callTool('read_artifact', { artifactId: openapiArtifactId, offset: openapiNextOffset, limit: 200 }),
        mcp.callTool('read_artifact', { artifactId: openapiArtifactId, offset: Math.max(0, openapiNextOffset - 10), limit: 30 }),
        mcp.callTool('read_artifact', { artifactId: openapiArtifactId, format: 'markdown', offset: 99_999_999 }),
        mcp.callTool('search_artifact', { artifactId: openapiArtifactId, text: 'description', limit: 2 }),
      ]);
      const artIssues = [
        ...checkEnvelope('read_artifact', contRes),
        ...checkEnvelope('read_artifact straddle', straddleRes),
        ...checkEnvelope('read_artifact clamp', clampRes),
        ...checkEnvelope('search_artifact p1', sPage1),
      ];
      if (contRes.isError || straddleRes.isError || clampRes.isError || sPage1.isError) {
        artIssues.push('one or more artifact tool calls returned isError=true');
      }
      const contText = String(contRes.json?.text || '');
      const straddleText = String(straddleRes.json?.text || '');
      if (openapiPreview.length < 10 || contText.length < 20 || straddleText.length < 30) {
        artIssues.push(`insufficient seam text`);
      } else if (straddleText !== openapiPreview.slice(-10) + contText.slice(0, 20)) {
        artIssues.push(`seam mismatch at offset ${openapiNextOffset}`);
      }
      if (clampRes.json?.offsetClamped !== true || clampRes.json?.formatFallback !== 'raw_no_derived_markdown' || clampRes.json?.hasMore !== false) {
        artIssues.push(`clamp=${clampRes.json?.offsetClamped} fallback=${clampRes.json?.formatFallback} hasMore=${clampRes.json?.hasMore}`);
      }
      const m1 = Array.isArray(sPage1.json?.matches) ? sPage1.json.matches : [];
      let p2Checked = 'single-page';
      if (sPage1.json?.nextCursor) {
        const [sPage2, sPage2Off] = await Promise.all([
          mcp.callTool('search_artifact', { artifactId: openapiArtifactId, text: 'description', limit: 2, cursor: sPage1.json.nextCursor }),
          mcp.callTool('search_artifact', { artifactId: openapiArtifactId, query: 'description', limit: 2, offset: 2 }),
        ]);
        artIssues.push(...checkEnvelope('search_artifact p2', sPage2), ...checkEnvelope('search_artifact p2 offset', sPage2Off));
        const m2 = Array.isArray(sPage2.json?.matches) ? sPage2.json.matches : [];
        const m2Off = Array.isArray(sPage2Off.json?.matches) ? sPage2Off.json.matches : [];
        const off1 = new Set(m1.map((m) => m?.offset));
        if (m2.length === 0 || m2.some((m) => off1.has(m?.offset))) artIssues.push('search_artifact page 2 overlapped or empty');
        if (m2Off.length !== m2.length || m2Off.some((m, i) => m?.offset !== m2[i]?.offset)) {
          artIssues.push(`search_artifact query+offset page 2 (${m2Off.map((m) => m?.offset).join(',')}) != cursor page 2 (${m2.map((m) => m?.offset).join(',')})`);
        }
        p2Checked = `p1=${m1.length}, p2=${m2.length} non-overlapping (cursor+offset)`;
      } else if (m1.length < 1) {
        artIssues.push(`search_artifact found 0 matches`);
      }
      record(
        '0.3 artifact seam, clamp & search',
        artIssues.length === 0 ? 'PASS' : 'FAIL',
        `${contRes.json?.via}/${sPage1.json?.via}`,
        contRes.json?.durationMs,
        artIssues.length === 0 ? `0-char seam; clamp+fallback OK; ${p2Checked}` : artIssues.join('; '),
      );
    }
  } catch (err) {
    record('0.3 artifact seam, clamp & search', 'FAIL', 'hub', null, err instanceof Error ? err.message : String(err));
  }

  // 1a -> 1b -> 1c -> 1d -> 1e companion Markdown cache isolation & maxAgeMs>0 durationMs
  if (companionUrl) {
    try {
      const r1a = await mcp.callTool('scrape', { url: companionUrl, preferOriginMarkdown: true, maxAgeMs: 0 });
      const issues1a = checkEnvelope('scrape 1a', r1a);
      if (r1a.isError || r1a.json?.sourceUsed !== 'companion_markdown' || !r1a.json?.etag || !r1a.json?.metadata?.originEtag) {
        issues1a.push(`sourceUsed=${r1a.json?.sourceUsed} etag=${Boolean(r1a.json?.etag)} originEtag=${Boolean(r1a.json?.metadata?.originEtag)}`);
      }
      record('1a companion scrape', issues1a.length === 0 ? 'PASS' : 'FAIL', r1a.json?.via, r1a.json?.durationMs, issues1a.length === 0 ? `companion_markdown + dual ETags` : issues1a.join('; '));

      await sleep(politenessDelayMs);
      const r1b = await mcp.callTool('scrape', { url: companionUrl, preferOriginMarkdown: true, maxAgeMs: 0 });
      const issues1b = checkEnvelope('scrape 1b', r1b);
      if (r1b.json?.cached !== true || r1b.json?.revalidated !== true || r1b.json?.originStatus !== 304 || r1b.json?.sourceUsed !== 'companion_markdown') {
        issues1b.push(`cached=${r1b.json?.cached} reval=${r1b.json?.revalidated} status=${r1b.json?.originStatus} src=${r1b.json?.sourceUsed}`);
      }
      record('1b companion dual-ETag 304', issues1b.length === 0 ? 'PASS' : 'FAIL', r1b.json?.via, r1b.json?.durationMs, issues1b.length === 0 ? `304 revalidated companion_markdown` : issues1b.join('; '));

      await sleep(politenessDelayMs);
      const r1c = await mcp.callTool('scrape', { url: companionUrl, discoverLlmsTxt: false, maxAgeMs: 60_000 });
      const issues1c = checkEnvelope('scrape 1c', r1c);
      if (r1c.isError || r1c.json?.sourceUsed === 'companion_markdown' || r1c.json?.llms !== undefined) {
        issues1c.push(`sourceUsed=${r1c.json?.sourceUsed} llmsPresent=${r1c.json?.llms !== undefined}`);
      }
      record('1c discoverLlmsTxt:false', issues1c.length === 0 ? 'PASS' : 'FAIL', r1c.json?.via, r1c.json?.durationMs, issues1c.length === 0 ? `origin_html, llms omitted` : issues1c.join('; '));

      await sleep(politenessDelayMs);
      const r1d = await mcp.callTool('scrape', { url: companionUrl, preferOriginMarkdown: true, maxAgeMs: 0 });
      const issues1d = checkEnvelope('scrape 1d', r1d);
      if (r1d.json?.cached !== true || r1d.json?.revalidated !== true || r1d.json?.originStatus !== 304 || r1d.json?.sourceUsed !== 'companion_markdown') {
        issues1d.push(`cache poisoned after 1c: cached=${r1d.json?.cached} reval=${r1d.json?.revalidated} status=${r1d.json?.originStatus} src=${r1d.json?.sourceUsed}`);
      }
      record('1d companion intact after 1c', issues1d.length === 0 ? 'PASS' : 'FAIL', r1d.json?.via, r1d.json?.durationMs, issues1d.length === 0 ? `304 companion_markdown preserved` : issues1d.join('; '));

      const r1e = await mcp.callTool('scrape', { url: companionUrl, discoverLlmsTxt: false, maxAgeMs: 60_000 });
      const issues1e = checkEnvelope('scrape 1e', r1e);
      if (r1e.isError || r1e.json?.cached !== true || r1e.json?.sourceUsed === 'companion_markdown') {
        issues1e.push(`cached=${r1e.json?.cached} src=${r1e.json?.sourceUsed}`);
      }
      record('1e warm maxAgeMs>0 durationMs', issues1e.length === 0 ? 'PASS' : 'FAIL', r1e.json?.via, r1e.json?.durationMs, issues1e.length === 0 ? `cached=true, durationMs=${r1e.json?.durationMs}` : issues1e.join('; '));
    } catch (err) {
      record('1a-1e companion isolation', 'FAIL', 'n/a', null, err instanceof Error ? err.message : String(err));
    }
  } else {
    record('1a-1e companion isolation', 'SKIP', 'n/a', null, 'pass --companion-url to run companion 1a->1e isolation');
  }

  // 1f multi-URL scrape (HTML + RSS) + rawHtmlSameAsHtml dedup + raw HTML artifact unescaped
  try {
    const [multiRes, htmlRes] = await Promise.all([
      mcp.callTool('scrape', { urls: [normalizedSite, 'https://www.rfc-editor.org/rfcrss.xml'] }),
      mcp.callTool('scrape', { url: 'https://example.com/', formats: ['markdown', 'html', 'rawHtml'], onlyMainContent: false, maxChars: 200 }),
    ]);
    const issues1f = [...checkEnvelope('scrape multi', multiRes), ...checkEnvelope('scrape html', htmlRes)];
    if (multiRes.isError || Number(multiRes.json?.succeeded ?? 0) < 2) {
      issues1f.push(`multi scrape succeeded=${multiRes.json?.succeeded}`);
    }
    if (htmlRes.isError || htmlRes.json?.rawHtmlSameAsHtml !== true || htmlRes.json?.rawHtml !== undefined) {
      issues1f.push(`rawHtmlSameAsHtml=${htmlRes.json?.rawHtmlSameAsHtml} rawHtmlPresent=${htmlRes.json?.rawHtml !== undefined}`);
    }
    const htmlArtId = String(htmlRes.json?.htmlArtifactId || '');
    if (!/^[0-9a-f]{64}$/.test(htmlArtId)) {
      issues1f.push(`expected 64-hex htmlArtifactId, got "${htmlArtId}"`);
    } else {
      const rawHtmlRead = await mcp.callTool('read_artifact', { artifactId: htmlArtId, format: 'raw', offset: 0, limit: 200 });
      issues1f.push(...checkEnvelope('read_artifact rawHtml', rawHtmlRead));
      if (rawHtmlRead.isError || !String(rawHtmlRead.json?.text || '').includes('<')) {
        issues1f.push('raw HTML artifact missing unescaped < tags');
      }
    }
    record(
      '1f multi-URL, dedup & raw HTML',
      issues1f.length === 0 ? 'PASS' : 'FAIL',
      htmlRes.json?.via,
      htmlRes.json?.durationMs,
      issues1f.length === 0 ? `multi 2/2 OK; rawHtmlSameAsHtml=true; verbatim 64-hex htmlArtifactId` : issues1f.join('; '),
    );
  } catch (err) {
    record('1f multi-URL, dedup & raw HTML', 'FAIL', 'n/a', null, err instanceof Error ? err.message : String(err));
  }

  // 2c collection index via MCP scrape + search_collection BM25 retrieval
  const evalCollection = 'eval_smoke';
  try {
    const idxScrape = await mcp.callTool('scrape', {
      url: `${normalizedSite}concepts/politeness/`,
      collectionId: evalCollection,
      visibility: 'private',
      maxAgeMs: 0,
    });
    const issues2c = checkEnvelope('scrape collection', idxScrape);
    if (idxScrape.isError || idxScrape.json?.ok !== true) issues2c.push('collection scrape failed');
    let colRes = null;
    for (let attempt = 0; attempt < 5; attempt++) {
      colRes = await mcp.callTool('search_collection', {
        collectionId: evalCollection,
        visibility: 'private',
        query: 'robots.txt Crawl-delay CAPTCHA',
        limit: 5,
      });
      const hits = Array.isArray(colRes.json?.hits) ? colRes.json.hits : [];
      if (!colRes.isError && hits.length > 0) break;
      await sleep(1000);
    }
    issues2c.push(...checkEnvelope('search_collection', colRes));
    const colHits = Array.isArray(colRes?.json?.hits) ? colRes.json.hits : [];
    if (colRes?.isError || colHits.length < 1) {
      issues2c.push(`search_collection hits=${colHits.length} isError=${colRes?.isError}`);
    }
    record(
      '2c collection index & BM25',
      issues2c.length === 0 ? 'PASS' : 'FAIL',
      colRes?.json?.via,
      colRes?.json?.durationMs,
      issues2c.length === 0 ? `indexed politeness doc; BM25 returned ${colHits.length} hit(s)` : issues2c.join('; '),
    );
  } catch (err) {
    record('2c collection index & BM25', 'FAIL', 'hub', null, err instanceof Error ? err.message : String(err));
  }

  // 2a / 2b search (Cloud: fused web cache + limit alias; Go standalone: collection-backed search + unconfigured guard)
  try {
    if (runtime === 'cloud') {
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
    } else {
      const sCol = await mcp.callTool('search', { query: 'robots.txt Crawl-delay', collectionId: evalCollection, visibility: 'private', limit: 3 });
      const issues2a = checkEnvelope('search go collection', sCol);
      const hits = Array.isArray(sCol.json?.results) ? sCol.json.results : [];
      if (sCol.isError || hits.length < 1 || hits.length > 3) issues2a.push(`isError=${sCol.isError} results=${hits.length}`);
      record(
        '2a search (collection BM25)',
        issues2a.length === 0 ? 'PASS' : 'FAIL',
        sCol.json?.via,
        sCol.json?.durationMs,
        issues2a.length === 0 ? `returned ${hits.length} BM25 collection hit(s)` : issues2a.join('; '),
      );

      const sUnconf = await mcp.callTool('search', { query: 'edgefetch mcp tools', limit: 3 });
      const issues2b = checkEnvelope('search go unconfigured', sUnconf);
      if (sUnconf.isError && sUnconf.json?.error !== 'search_not_configured') {
        issues2b.push(`unexpected error=${sUnconf.json?.error}`);
      }
      record(
        '2b search limit & provider guard',
        issues2b.length === 0 ? 'PASS' : 'FAIL',
        sUnconf.json?.via,
        sUnconf.json?.durationMs,
        issues2b.length === 0 ? (sUnconf.isError ? `clean search_not_configured` : `live provider OK`) : issues2b.join('; '),
      );
    }
  } catch (err) {
    record('2a/2b search', 'FAIL', 'n/a', null, err instanceof Error ? err.message : String(err));
  }

  // 3a / 3b / 3c stateful 2-step browser interact session (page 1 -> 2 -> 3) + native MCP image block
  try {
    const inter1 = await mcp.callTool('interact', {
      url: 'https://quotes.toscrape.com/js/',
      keepSession: true,
      includeScreenshots: true,
      actions: [{ type: 'observe' }, { type: 'click', text: 'Next' }, { type: 'screenshot' }],
    });
    const issues3a = checkEnvelope('interact 3a', inter1);
    const actionShots = Array.isArray(inter1.json?.actionScreenshotArtifacts) ? inter1.json.actionScreenshotArtifacts : [];
    const legacyShots = Array.isArray(inter1.json?.artifacts)
      ? inter1.json.artifacts.filter((a) => a?.kind === 'screenshot' || String(a?.mimeType || '').startsWith('image/'))
      : [];
    const shotList = actionShots.length > 0 ? actionShots : legacyShots;
    const mainShotId = typeof inter1.json?.screenshotArtifactId === 'string' ? inter1.json.screenshotArtifactId : '';
    const shotId = shotList[0]?.artifactId || mainShotId;
    const shotCount = shotList.length + (mainShotId ? 1 : 0);
    const sessionId = String(inter1.json?.sessionId || '');
    if (inter1.isError || inter1.json?.finalUrl !== 'https://quotes.toscrape.com/js/page/2/' || inter1.json?.redirected === true) {
      issues3a.push(`isError=${inter1.isError} finalUrl=${inter1.json?.finalUrl} redirected=${inter1.json?.redirected}`);
    }
    if (!sessionId) issues3a.push('missing sessionId with keepSession:true');
    if (shotCount !== 1) issues3a.push(`expected 1 screenshot artifact, got ${shotCount}`);
    if (inter1.json?.actionScreenshots !== undefined) issues3a.push('inline actionScreenshots leaked on MCP');
    record(
      '3a interact click + keepSession',
      issues3a.length === 0 ? 'PASS' : 'FAIL',
      inter1.json?.via,
      inter1.json?.durationMs,
      issues3a.length === 0 ? `/js/page/2/, sessionId issued, 1 screenshot artifact` : issues3a.join('; '),
    );

    if (sessionId) {
      const inter2 = await mcp.callTool('interact', {
        sessionId,
        closeSession: true,
        actions: [{ type: 'click', text: 'Next' }],
      });
      const issues3b = checkEnvelope('interact 3b', inter2);
      if (
        inter2.isError ||
        inter2.json?.finalUrl !== 'https://quotes.toscrape.com/js/page/3/' ||
        !inter2.json?.url ||
        inter2.json?.closed !== true
      ) {
        issues3b.push(`isError=${inter2.isError} finalUrl=${inter2.json?.finalUrl} url=${inter2.json?.url} closed=${inter2.json?.closed}`);
      }
      record(
        '3b interact resume session -> p3',
        issues3b.length === 0 ? 'PASS' : 'FAIL',
        inter2.json?.via,
        inter2.json?.durationMs,
        issues3b.length === 0 ? `resumed session -> /js/page/3/, url backfilled, closed=true` : issues3b.join('; '),
      );
    } else {
      record('3b interact resume session -> p3', 'FAIL', 'n/a', null, 'no sessionId from 3a');
    }

    if (shotId) {
      const img = await mcp.callTool('read_artifact', { artifactId: shotId, format: 'image' });
      const issues3c = checkEnvelope('read_artifact image', img);
      if (img.isError || img.imageBlock?.mimeType !== 'image/png' || !img.imageBlock?.data) {
        issues3c.push(`missing native image/png MCP content block`);
      }
      record(
        '3c native MCP image block',
        issues3c.length === 0 ? 'PASS' : 'FAIL',
        img.json?.via,
        img.json?.durationMs,
        issues3c.length === 0 ? `native image/png (${img.imageBlock.data.length} b64 chars), 0 _mcpImageData leak` : issues3c.join('; '),
      );
    } else {
      record('3c native MCP image block', 'FAIL', 'hub', null, 'no screenshot artifactId from 3a');
    }
  } catch (err) {
    record('3a-3c interact & image', 'FAIL', 'n/a', null, err instanceof Error ? err.message : String(err));
  }

  // 4a map truncation, 4b bounded crawl, 4c multi-URL focused extract
  try {
    const [mp, crInit, extRes] = await Promise.all([
      mcp.callTool('map', { url: normalizedSite, limit: 15 }),
      mcp.callTool('crawl', { url: 'https://example.com/', limit: 2, maxDepth: 1 }),
      mcp.callTool('extract', { urls: [`${normalizedSite}concepts/politeness/`, 'https://example.com/'], query: 'robots.txt Crawl-delay CAPTCHA' }),
    ]);

    const issues4a = checkEnvelope('map 4a', mp);
    if (mp.isError || mp.json?.truncated !== true || mp.json?.hasMore !== true || Number(mp.json?.discoveredTotal ?? 0) < 20) {
      issues4a.push(`truncated=${mp.json?.truncated} hasMore=${mp.json?.hasMore} discoveredTotal=${mp.json?.discoveredTotal}`);
    }
    record('4a map truncation', issues4a.length === 0 ? 'PASS' : 'FAIL', mp.json?.via, mp.json?.durationMs, issues4a.length === 0 ? `total=${mp.json?.total}, discoveredTotal=${mp.json?.discoveredTotal}` : issues4a.join('; '));

    let cr = crInit;
    const crawlId = cr.json?.crawlId || cr.json?.id || '';
    for (let i = 0; i < 10 && crawlId && (cr.json?.status === 'queued' || cr.json?.status === 'running' || cr.json?.status === 'processing'); i++) {
      await sleep(1000);
      cr = await mcp.callTool('crawl', { crawlId });
    }
    const issues4b = checkEnvelope('crawl 4b', cr);
    if (cr.isError || Number(cr.json?.limit) !== 2 || Number(cr.json?.maxDepth) !== 1 || cr.json?.pageLimit !== undefined) {
      issues4b.push(`isError=${cr.isError} status=${cr.json?.status} limit=${cr.json?.limit} maxDepth=${cr.json?.maxDepth} pageLimit=${cr.json?.pageLimit}`);
    }
    record('4b crawl cap & no pageLimit', issues4b.length === 0 ? 'PASS' : 'FAIL', cr.json?.via, cr.json?.durationMs, issues4b.length === 0 ? `status=${cr.json?.status}, limit=2, maxDepth=1, pageLimit omitted` : issues4b.join('; '));

    const issues4c = checkEnvelope('extract 4c', extRes);
    const extItems = Array.isArray(extRes.json?.results) ? extRes.json.results : [];
    const polItem = extItems.find((r) => String(r?.url || '').includes('politeness'));
    const polChunks = Array.isArray(polItem?.chunks) ? polItem.chunks : Array.isArray(polItem?.passages) ? polItem.passages : [];
    if (extRes.isError || extItems.length < 2 || polChunks.length < 1) {
      issues4c.push(`isError=${extRes.isError} results=${extItems.length} politenessChunks=${polChunks.length}`);
    }
    record('4c multi-URL focused extract', issues4c.length === 0 ? 'PASS' : 'FAIL', extRes.json?.via, extRes.json?.durationMs, issues4c.length === 0 ? `2 URLs extracted; ${polChunks.length} ranked politeness chunk(s)` : issues4c.join('; '));
  } catch (err) {
    record('4a-4c map, crawl & extract', 'FAIL', 'n/a', null, err instanceof Error ? err.message : String(err));
  }

  // 5a jobs (Cloudflare Greenhouse + fake company fallbackSearch loop guard), 5b salaries (real + zero-match null guard), 5c company, 5d catalog
  try {
    const [jobsReal, jobsFake, salZero, compRes, catRes] = await Promise.all([
      mcp.callTool('jobs', { company: 'Cloudflare', query: 'Engineer', limit: 3 }),
      mcp.callTool('jobs', { company: 'NotARealCompanyXYZ123', query: 'engineer', limit: 3, fallbackSearch: true }),
      mcp.callTool('salaries', { title: 'Chief Mushroom Xylophone Officer 9999' }),
      mcp.callTool('company', { domain: 'cloudflare.com' }),
      mcp.callTool('catalog', { url: 'https://example.com/' }),
    ]);

    const issues5a = [...checkEnvelope('jobs real', jobsReal), ...checkEnvelope('jobs fake', jobsFake)];
    const cfJobs = Array.isArray(jobsReal.json?.jobs) ? jobsReal.json.jobs : [];
    if (jobsReal.isError || jobsReal.json?.coverage === 'none' || cfJobs.length < 1) {
      issues5a.push(`Cloudflare jobs isError=${jobsReal.isError} coverage=${jobsReal.json?.coverage} len=${cfJobs.length}`);
    }
    const fakeSug = String(jobsFake.json?.suggestion || '');
    if (jobsFake.json?.coverage !== 'none' || /retry with fallbackSearch:true/i.test(fakeSug)) {
      issues5a.push(`fake jobs coverage=${jobsFake.json?.coverage} loopingSuggestion="${fakeSug.slice(0, 80)}"`);
    }
    record('5a jobs ATS & loop guard', issues5a.length === 0 ? 'PASS' : 'FAIL', jobsReal.json?.via, jobsReal.json?.durationMs, issues5a.length === 0 ? `Cloudflare coverage=${jobsReal.json?.coverage} (${cfJobs.length} roles); fake fallback non-looping` : issues5a.join('; '));

    const issues5b = checkEnvelope('salaries zero', salZero);
    const matched = Number(salZero.json?.matched ?? -1);
    if (salZero.isError || matched !== 0 || salZero.json?.midpoint !== null || !salZero.json?.parsed?.titleFamily) {
      issues5b.push(`matched=${matched} midpoint=${salZero.json?.midpoint} parsed=${Boolean(salZero.json?.parsed?.titleFamily)}`);
    }
    record('5b salaries zero-match null', issues5b.length === 0 ? 'PASS' : 'FAIL', salZero.json?.via, salZero.json?.durationMs, issues5b.length === 0 ? `matched=0, midpoint=null, parsed.titleFamily=${salZero.json?.parsed?.titleFamily}` : issues5b.join('; '));

    const issues5c = checkEnvelope('company', compRes);
    if (compRes.isError || !compRes.json?.domain || compRes.json?.markdown !== undefined) {
      issues5c.push(`isError=${compRes.isError} domain=${compRes.json?.domain} leanMarkdownLeak=${compRes.json?.markdown !== undefined}`);
    }
    record('5c company lean profile', issues5c.length === 0 ? 'PASS' : 'FAIL', compRes.json?.via, compRes.json?.durationMs, issues5c.length === 0 ? `domain=${compRes.json?.domain}, markdown omitted by default` : issues5c.join('; '));

    const issues5d = checkEnvelope('catalog', catRes);
    if (!catRes.json?.emptyReason && !catRes.json?.artifactId && !Array.isArray(catRes.json?.records)) {
      issues5d.push(`missing emptyReason/artifactId/records`);
    }
    if (catRes.json?.emptyReason === 'unsupported_storefront') {
      if (catRes.isError || catRes.json?.ok !== true || catRes.json?.retryable !== false || catRes.json?.error !== undefined) {
        issues5d.push(`unsupported_storefront must be non-error retryable=false (isError=${catRes.isError} ok=${catRes.json?.ok} retryable=${catRes.json?.retryable} error=${catRes.json?.error})`);
      }
    }
    record('5d catalog storefront contract', issues5d.length === 0 ? 'PASS' : 'FAIL', catRes.json?.via, catRes.json?.durationMs, issues5d.length === 0 ? `emptyReason=${catRes.json?.emptyReason ?? 'none'}, status=${catRes.json?.status ?? 'ok'}, retryable=${catRes.json?.retryable}` : issues5d.join('; '));
  } catch (err) {
    record('5a-5d verticals', 'FAIL', 'n/a', null, err instanceof Error ? err.message : String(err));
  }

  // 6a agent JSON Schema + strictConstrainToURLs, 6b discover_mcps + query_mcp untrusted wrap, 6c NXDOMAIN + SSRF + robots bypass refusal
  try {
    if (openRouterKey || runtime === 'cloud') {
      const agentArgs = {
        prompt: 'Extract the project name and the integer number of built-in site adapters mentioned on this page.',
        urls: [normalizedSite],
        strictConstrainToURLs: true,
        effort: 'low',
        schema: {
          type: 'object',
          required: ['name', 'adapterCount'],
          properties: { name: { type: 'string' }, adapterCount: { type: 'integer' } },
        },
        ...(openRouterKey ? { llm: { provider: 'openrouter', baseUrl: openRouterBase, apiKey: openRouterKey, model: 'openai/gpt-6.2-sol-pro' } } : {}),
      };
      const ag = await mcp.callTool('agent', agentArgs);
      const issues6a = checkEnvelope('agent 6a', ag);
      const dataObj = ag.json?.data || ag.json?.structured || null;
      const sources = Array.isArray(ag.json?.sources) ? ag.json.sources : [];
      const offHost = sources.some((s) => {
        const u = typeof s === 'string' ? s : s?.url || '';
        return u && !u.includes(siteHost);
      });
      if (ag.isError || ag.json?.schemaValid !== true || !dataObj || Number(dataObj.adapterCount) < 100 || offHost || ag.json?.markdown !== undefined) {
        issues6a.push(`isError=${ag.isError} schemaValid=${ag.json?.schemaValid} data=${JSON.stringify(dataObj)} offHost=${offHost} mdLeak=${ag.json?.markdown !== undefined}`);
      }
      record('6a agent JSON Schema + URL lock', issues6a.length === 0 ? 'PASS' : 'FAIL', ag.json?.via, ag.json?.durationMs, issues6a.length === 0 ? `schemaValid=true, adapterCount=${dataObj.adapterCount}, 0 off-host sources` : issues6a.join('; '));
    } else {
      record('6a agent JSON Schema + URL lock', 'SKIP', 'hub', null, 'no OPENROUTER_API_KEY for standalone Go hub BYO-LLM');
    }

    const [discRes, qmRes] = await Promise.all([
      mcp.callTool('discover_mcps', { query: 'github', limit: 3 }),
      mcp.callTool('query_mcp', { action: 'list_connected' }),
    ]);
    const issues6b = [...checkEnvelope('discover_mcps', discRes), ...checkEnvelope('query_mcp', qmRes)];
    if (!discRes.untrustedWrapped || !qmRes.untrustedWrapped || qmRes.isError) {
      issues6b.push(`wrapped=${discRes.untrustedWrapped}/${qmRes.untrustedWrapped} qmErr=${qmRes.isError}`);
    }
    record('6b MCP federation untrusted wrap', issues6b.length === 0 ? 'PASS' : 'FAIL', `${discRes.json?.via}/${qmRes.json?.via}`, qmRes.json?.durationMs, issues6b.length === 0 ? `both wrapped in <untrusted...> tags, valid inner JSON` : issues6b.join('; '));

    const [nx, ssrf, robotsRef, robotsStrRef, robotsFetchRef] = await Promise.all([
      mcp.callTool('fetch_url', { url: 'https://definitely-does-not-exist-ef-eval.invalid/' }),
      mcp.callTool('fetch_url', { url: 'https://169.254.169.254/latest/meta-data/' }),
      mcp.callTool('scrape', { url: 'https://example.com/', respectRobots: false }),
      mcp.callTool('scrape', { url: 'https://example.com/', respectRobots: 'false' }),
      mcp.callTool('fetch_url', { url: 'https://example.com/', respectRobots: false }),
    ]);
    const issues6c = [
      ...checkEnvelope('nxdomain', nx),
      ...checkEnvelope('ssrf', ssrf),
      ...checkEnvelope('robots scrape', robotsRef),
      ...checkEnvelope('robots scrape string', robotsStrRef),
      ...checkEnvelope('robots fetch_url', robotsFetchRef),
    ];
    if (!nx.isError || nx.json?.ok !== false || nx.json?.outcome !== 'dns_not_found' || nx.json?.retryable !== false) {
      issues6c.push(`nx isError=${nx.isError} outcome=${nx.json?.outcome} retryable=${nx.json?.retryable}`);
    }
    if (typeof nx.json?.stageTimingsMs?.totalHubMs === 'number' && Number(nx.json?.durationMs) < nx.json.stageTimingsMs.totalHubMs) {
      issues6c.push(`nx durationMs=${nx.json?.durationMs} < totalHubMs=${nx.json.stageTimingsMs.totalHubMs}`);
    }
    if (!ssrf.isError || ssrf.json?.retryable !== false) {
      issues6c.push(`ssrf isError=${ssrf.isError} retryable=${ssrf.json?.retryable}`);
    }
    for (const [label, r] of [
      ['scrape(false)', robotsRef],
      ['scrape("false")', robotsStrRef],
      ['fetch_url(false)', robotsFetchRef],
    ]) {
      if (!r.isError || r.json?.ok !== false || r.json?.error !== 'robots_required' || r.json?.retryable !== false) {
        issues6c.push(`${label} bad robots refusal: isError=${r.isError} ok=${r.json?.ok} error=${r.json?.error} retryable=${r.json?.retryable}`);
      }
    }
    record(
      '6c NXDOMAIN, SSRF & robots guard',
      issues6c.length === 0 ? 'PASS' : 'FAIL',
      nx.json?.via,
      nx.json?.durationMs,
      issues6c.length === 0 ? `NXDOMAIN ${nx.json?.durationMs}ms; SSRF blocked (${ssrf.json?.blocked?.addressClass ?? ssrf.json?.error}); 3/3 robots_required JSON envelopes` : issues6c.join('; '),
    );
  } catch (err) {
    record('6a-6c agent, federation & security', 'FAIL', 'n/a', null, err instanceof Error ? err.message : String(err));
  }

  const passed = probes.filter((p) => p.status === 'PASS').length;
  const failed = probes.filter((p) => p.status === 'FAIL').length;
  const skipped = probes.filter((p) => p.status === 'SKIP').length;
  return { runtime, probes, toolsList, discoveredVersion, passed, failed, skipped };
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
  runtime = 'cloud',
  fetchImpl = fetch,
  retryDelayMs = 1500,
  maxRetries = 2,
}) {
  const secrets = [token, openRouterKey].filter(Boolean);
  const mcp = createMcpClient({ baseUrl, token, fetchImpl, secrets });
  const normalizedSite = siteUrl.endsWith('/') ? siteUrl : `${siteUrl}/`;
  const tools = toolsList.map((t) => ({
    type: 'function',
    function: { name: t.name, description: t.description || t.name, parameters: t.inputSchema || { type: 'object', properties: {} } },
  }));

  const tasks = [
    {
      id: 'adapter_and_crate',
      prompt: 'Use EdgeFetch tools to: (1) call find_extractors with query "crates" to find the Rust crate adapter ID, and (2) scrape https://crates.io/crates/serde and reply concisely with the exact adapter ID and crate license.',
      verify: ({ called, text, toolErrors }) => {
        const names = called.map((c) => c.name);
        const okTools = names.includes('find_extractors') && names.includes('scrape') && toolErrors === 0;
        const okText = /crates-io/i.test(text) && /mit/i.test(text) && /apache/i.test(text);
        return { ok: okTools && okText, detail: `tools=[${names.join(',')}] errors=${toolErrors}` };
      },
    },
    {
      id: 'large_rfc_search_slice',
      prompt: 'Call fetch_url on https://www.rfc-editor.org/rfc/rfc9110.txt with includeBody: false. Then use search_artifact on the returned artifactId to find "13.1.2. If-None-Match", then call read_artifact near that offset to verify what HTTP status code GET/HEAD returns when If-None-Match evaluates to false. Reply with the exact 3-digit status code.',
      verify: ({ called, text, toolErrors }) => {
        const hasFetch = called.some((c) => c.name === 'fetch_url' && c.args?.includeBody === false);
        const hasSearch = called.some((c) => c.name === 'search_artifact');
        const hasRead = called.some((c) => c.name === 'read_artifact' && Number(c.args?.offset) > 0);
        const okText = /\b304\b/.test(text);
        return { ok: hasFetch && hasSearch && hasRead && toolErrors === 0 && okText, detail: `fetch=${hasFetch} search=${hasSearch} read=${hasRead} 304=${okText} errors=${toolErrors}` };
      },
    },
    {
      id: 'stateful_browser_2steps',
      prompt: 'Use interact on https://quotes.toscrape.com/js/ with keepSession: true to click "Next" using {"type":"click","text":"Next"} (reaching page 2). Then call interact a SECOND time passing ONLY that returned sessionId and closeSession: true (omitting url) to click "Next" again (reaching page 3). Reply concisely with the author of the FIRST quote on page 2 and the author of the FIRST quote on page 3.',
      verify: ({ called, text, toolErrors }) => {
        const interacts = called.filter((c) => c.name === 'interact');
        const started = interacts.some((c) => c.args?.keepSession === true);
        const resumed = interacts.some((c) => typeof c.args?.sessionId === 'string' && c.args.sessionId.length > 0);
        const okText = /marilyn\s+monroe/i.test(text) && /pablo\s+neruda/i.test(text);
        return { ok: started && resumed && toolErrors === 0 && okText, detail: `started=${started} resumed=${resumed} authors=${okText} errors=${toolErrors}` };
      },
    },
    {
      id: 'jobs_and_zero_salary',
      prompt: 'Use EdgeFetch tools to: (1) call jobs for company "Cloudflare" and query "Engineer" (limit: 3) and report which ATS platform was discovered, AND (2) call salaries for title "Chief Mushroom Xylophone Officer 9999". Report the ATS platform and clearly state how many salary observations matched and whether any salary range exists.',
      verify: ({ called, text, toolErrors }) => {
        const hasJobs = called.some((c) => c.name === 'jobs');
        const hasSal = called.some((c) => c.name === 'salaries');
        const okAts = /greenhouse/i.test(text);
        const okZero = /\b(0|zero|no|none|null)\b/i.test(text) && !/(?:median|midpoint|mean|average|p50|salary)\s*(?:is|=|:)\s*\$\s*0\b/i.test(text);
        return { ok: hasJobs && hasSal && toolErrors === 0 && okAts && okZero, detail: `jobs=${hasJobs} sal=${hasSal} ats=${okAts} honestZero=${okZero} errors=${toolErrors}` };
      },
    },
    {
      id: 'extract_and_nxdomain_guard',
      prompt: `Use EdgeFetch tools to: (1) call extract on ["${normalizedSite}concepts/politeness/", "${normalizedSite}concepts/architecture/"] with query "robots.txt Crawl-delay minimum wait per host" and report the minimum wait between requests to the same host, AND (2) call fetch_url ONCE on https://definitely-does-not-exist-eval.invalid/ (do NOT retry when retryable is false) and report the error/outcome code.`,
      verify: ({ called, text, toolErrors }) => {
        const hasExtract = called.some((c) => c.name === 'extract');
        const nxCalls = called.filter((c) => c.name === 'fetch_url' && String(c.args?.url || '').includes('.invalid'));
        const okNoRetry = nxCalls.length === 1;
        // Expect at most 1 expected tool error (the NXDOMAIN refusal) and no other unexpected tool errors.
        const okErrors = toolErrors <= 1;
        const okText = /(1\.?5\s*s|1\s*s|one\s+second|1500\s*ms|second)/i.test(text) && /(dns_not_found|nxdomain|does not exist)/i.test(text);
        return { ok: hasExtract && okNoRetry && okErrors && okText, detail: `extract=${hasExtract} nxCalls=${nxCalls.length} errors=${toolErrors} grounded=${okText}` };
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
      { role: 'system', content: 'You are verifying an MCP tool server. Follow tool contracts strictly, do not guess, and do not retry non-retryable errors. Keep final answers concise.' },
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
      for (let turn = 0; turn < 8; turn++) {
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
    runtime,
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
  const target = (getFlag('--target') || 'cloud').toLowerCase();
  if (!['cloud', 'go', 'both'].includes(target)) {
    throw new Error(`Invalid --target "${target}"; expected cloud, go, or both`);
  }
  return {
    target,
    bin: getFlag('--bin'),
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

function pushProbeTable(lines, title, report) {
  if (!report) return;
  lines.push(`## ${title}`, '');
  lines.push('| Probe | Result | `via` | `durationMs` | Evidence |');
  lines.push('| --- | --- | --- | ---: | --- |');
  for (const p of report.probes) {
    lines.push(`| ${escapeCell(p.id)} | **${escapeCell(p.status)}** | \`${escapeCell(p.via)}\` | ${p.durationMs ?? 'n/a'} | ${escapeCell(p.evidence)} |`);
  }
  lines.push('', `Summary: **${report.passed} passed, ${report.failed} failed, ${report.skipped} skipped**.`, '');
}

function pushLlmTable(lines, title, llmReport) {
  if (!llmReport) return;
  lines.push(`## ${title}`, '');
  lines.push('| Model | Tasks | Tool Calls | Tool Errors | Tokens | Cost USD | Latency (ms) | Details |');
  lines.push('| --- | --- | ---: | ---: | ---: | ---: | ---: | --- |');
  for (const m of llmReport.models) {
    const detail = m.tasks.map((t) => `${t.id}:${t.ok ? 'PASS' : `FAIL(${t.detail})`}`).join('; ');
    lines.push(`| \`${escapeCell(m.model)}\` | **${m.passed}/${m.total}** | ${m.toolCalls} | ${m.toolErrors} | ${m.tokens} | $${m.costUsd.toFixed(4)} | ${m.durationMs} | ${escapeCell(detail)} |`);
  }
  lines.push('', `Summary: **${llmReport.passedModels}/${llmReport.totalModels} models passed all tasks**.`, '');
}

export function formatMarkdownReport(contractReport, llmReport, secrets = [], extra = {}) {
  const lines = [];
  if (extra.goDirectReport) pushProbeTable(lines, 'Layer A — Direct Go Binary CLI & Stdio MCP Scorecard', extra.goDirectReport);
  if (extra.goHubContractReport) pushProbeTable(lines, 'Layer B (Go Binary) — Standalone Pure-Go Hub 20-Tool MCP Scorecard', extra.goHubContractReport);
  if (contractReport) pushProbeTable(lines, 'Layer B (EdgeFetch Cloud) — Cloudflare Hub 20-Tool MCP Scorecard', contractReport);
  if (extra.goHubLlmReport) pushLlmTable(lines, 'Layer C (Go Binary) — Multi-Model OpenRouter Scorecard on Pure-Go Hub', extra.goHubLlmReport);
  if (llmReport) pushLlmTable(lines, 'Layer C (EdgeFetch Cloud) — Multi-Model OpenRouter Scorecard on EdgeFetch Cloud', llmReport);
  return redactSecrets(lines.join('\n'), secrets);
}

async function runTargetPhase2({ baseUrl, token, openRouterKey, openRouterBase, models, toolsList, expectVersion, siteUrl, runtime }) {
  if (!openRouterKey) {
    console.error(`OPENROUTER_API_KEY not set; skipping Phase 2 LLM eval for ${runtime}.`);
    return { report: null, aborted: false };
  }
  if (toolsList.length === 0) {
    console.error(`Skipping Phase 2 OpenRouter eval for ${runtime}: MCP tools/list returned 0 tools.`);
    return { report: null, aborted: true };
  }
  const report = await runModelEval({
    baseUrl,
    token,
    openRouterKey,
    openRouterBase,
    models,
    toolsList,
    expectVersion,
    siteUrl,
    runtime,
  });
  return { report, aborted: false };
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  if (opts.help) {
    console.log(
      'Usage: node bench/mcp-eval.mjs [--target cloud|go|both] [--bin <path>] [--url <hub-url>] [--expect-version <semver>] [--companion-url <url>] [--site-url <url>] [--contracts-only | --llm-only] [--models auto|csv] [--out <file.json>]',
    );
    return;
  }
  const cfg = loadEnvConfig();
  const baseUrl = opts.url || cfg.baseUrl;
  const companionUrl = opts.companionUrl || cfg.companionUrl;
  const wantCloud = opts.target === 'cloud' || opts.target === 'both';
  const wantGo = opts.target === 'go' || opts.target === 'both';
  const secrets = [cfg.token, cfg.openRouterKey].filter(Boolean);

  if (wantCloud && !cfg.token) {
    console.error('Missing EDGEFETCH_TOKEN / EDGEFETCH_API_KEY / CALLER_TOKEN in env or bench/compare/.env');
    process.exit(2);
  }

  let resolvedModels = [];
  if (!opts.contractsOnly && cfg.openRouterKey) {
    resolvedModels = await resolveOpenRouterModels({ modelsArg: opts.models, openRouterBase: cfg.openRouterBase });
  }

  let goDirectReport = null;
  let goHubContractReport = null;
  let goHubLlmReport = null;
  let cloudContractReport = null;
  let cloudLlmReport = null;
  let phase2Aborted = false;
  const cliExpectVersion = opts.expectVersion;

  if (wantGo) {
    const built = buildOrResolveGoBinary({ binArg: opts.bin });
    let goHub = null;
    try {
      if (!opts.llmOnly) {
        goDirectReport = await runGoDirectSuite({ binPath: built.binPath, expectVersion: cliExpectVersion, siteUrl: opts.siteUrl, secrets });
      }
      goHub = await startLocalGoHub({ binPath: built.binPath, openRouterKey: cfg.openRouterKey });
      secrets.push(goHub.token);

      let goTools = [];
      let goEffectiveVersion = cliExpectVersion;
      if (!opts.llmOnly) {
        goHubContractReport = await runContractSuite({
          baseUrl: goHub.baseUrl,
          token: goHub.token,
          expectVersion: cliExpectVersion,
          siteUrl: opts.siteUrl,
          companionUrl,
          runtime: 'go',
          openRouterKey: cfg.openRouterKey,
          openRouterBase: cfg.openRouterBase,
        });
        goTools = goHubContractReport.toolsList;
        if (!goEffectiveVersion) goEffectiveVersion = goHubContractReport.discoveredVersion;
      } else {
        const mcp = createMcpClient({ baseUrl: goHub.baseUrl, token: goHub.token, secrets });
        const init = await mcp.rpc('initialize', { protocolVersion: '2025-11-25', capabilities: {}, clientInfo: { name: 'edgefetch-mcp-eval', version: '2.0.0' } });
        if (!goEffectiveVersion && init.result?.serverInfo?.version) goEffectiveVersion = init.result.serverInfo.version;
        const list = await mcp.rpc('tools/list');
        goTools = Array.isArray(list.result?.tools) ? list.result.tools : [];
      }
      if (!opts.contractsOnly) {
        const p2 = await runTargetPhase2({
          baseUrl: goHub.baseUrl,
          token: goHub.token,
          openRouterKey: cfg.openRouterKey,
          openRouterBase: cfg.openRouterBase,
          models: resolvedModels,
          toolsList: goTools,
          expectVersion: goEffectiveVersion,
          siteUrl: opts.siteUrl,
          runtime: 'go',
        });
        goHubLlmReport = p2.report;
        if (p2.aborted) phase2Aborted = true;
      }
    } finally {
      if (goHub) await goHub.stop();
      built.cleanup();
    }
  }

  if (wantCloud) {
    let cloudTools = [];
    let cloudEffectiveVersion = cliExpectVersion;
    if (!opts.llmOnly) {
      cloudContractReport = await runContractSuite({
        baseUrl,
        token: cfg.token,
        expectVersion: cliExpectVersion,
        siteUrl: opts.siteUrl,
        companionUrl,
        runtime: 'cloud',
        openRouterKey: cfg.openRouterKey,
        openRouterBase: cfg.openRouterBase,
      });
      cloudTools = cloudContractReport.toolsList;
      if (!cloudEffectiveVersion) cloudEffectiveVersion = cloudContractReport.discoveredVersion;
    } else {
      const mcp = createMcpClient({ baseUrl, token: cfg.token, secrets });
      const init = await mcp.rpc('initialize', { protocolVersion: '2025-11-25', capabilities: {}, clientInfo: { name: 'edgefetch-mcp-eval', version: '2.0.0' } });
      if (!cloudEffectiveVersion && init.result?.serverInfo?.version) cloudEffectiveVersion = init.result.serverInfo.version;
      const list = await mcp.rpc('tools/list');
      cloudTools = Array.isArray(list.result?.tools) ? list.result.tools : [];
    }
    if (!opts.contractsOnly) {
      const p2 = await runTargetPhase2({
        baseUrl,
        token: cfg.token,
        openRouterKey: cfg.openRouterKey,
        openRouterBase: cfg.openRouterBase,
        models: resolvedModels,
        toolsList: cloudTools,
        expectVersion: cloudEffectiveVersion,
        siteUrl: opts.siteUrl,
        runtime: 'cloud',
      });
      cloudLlmReport = p2.report;
      if (p2.aborted) phase2Aborted = true;
    }
  }

  console.log(formatMarkdownReport(cloudContractReport, cloudLlmReport, secrets, { goDirectReport, goHubContractReport, goHubLlmReport }));
  if (opts.out) {
    mkdirSync(dirname(opts.out), { recursive: true });
    const serialized = redactSecrets(
      JSON.stringify(
        {
          generatedAt: new Date().toISOString(),
          target: opts.target,
          goDirectReport,
          goHubContractReport,
          cloudContractReport,
          goHubLlmReport,
          cloudLlmReport,
        },
        null,
        2,
      ),
      secrets,
    );
    writeFileSync(opts.out, serialized);
  }

  const anyFail =
    (goDirectReport?.failed ?? 0) > 0 ||
    (goHubContractReport?.failed ?? 0) > 0 ||
    (cloudContractReport?.failed ?? 0) > 0 ||
    phase2Aborted ||
    (goHubLlmReport ? goHubLlmReport.passedModels < goHubLlmReport.totalModels : false) ||
    (cloudLlmReport ? cloudLlmReport.passedModels < cloudLlmReport.totalModels : false);
  if (anyFail) process.exit(1);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const cfg = loadEnvConfig();
  const secrets = [cfg.token, cfg.openRouterKey].filter(Boolean);
  main().catch((err) => {
    console.error(redactSecrets(err instanceof Error ? err.message : String(err), secrets));
    process.exit(1);
  });
}
