// Hub parity, Cloudflare side (docs/HUB-NODE-PROCESSING-PLAN.md, phase 2).
//
// Sends every case in test/fixtures/hub-parity/corpus.json to the Cloudflare hub with node processing off, against
// the corpus's fixture sites, and checks the answers against golden.json. The Go side
// (cmd/edgefetch/hub_parity_test.go) sends the same cases through the code a node runs for a forwarded request and
// compares with the same golden.json, so the two hubs are held to one recorded contract.
//
// After an intended change to a Cloudflare hub response, regenerate with EDGEFETCH_PARITY_UPDATE=1, then rerun the
// Go test with EDGEFETCH_PARITY_UPDATE=1 to refresh gaps.json, and review both diffs.
import assert from 'node:assert/strict';
import { readFileSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import hubWorker from './helpers/worker-with-node.ts';
import { LocalAgentHubCoordinator } from './stubs/cf-storage-mocks.ts';

interface ParityCase {
  name: string;
  method: string;
  path: string;
  body?: unknown;
  view?: 'mcp-tool-names' | 'mcp-call' | 'openapi-operations';
  /** What the PDF OCR service answers. Without it, the hub has no such service. */
  ocrReply?: unknown;
}
interface ParityCorpus {
  volatileKeys: string[];
  sites: Record<string, { status?: number; contentType: string; body: string; noDNS?: boolean; readByNode?: string }>;
  cases: ParityCase[];
}
interface ParityRecord {
  status: number;
  contentType: string;
  body: unknown;
}

const OCR_SERVICE = 'https://ocr.example.com';
const OWNER = 'parity-owner-secret-0123456789abcdef';
const hubDir = process.env.EDGEFETCH_HUB_ROOT ?? process.cwd();
const corpusDir = resolve(hubDir, 'test', 'fixtures', 'hub-parity');
const corpus = JSON.parse(readFileSync(resolve(corpusDir, 'corpus.json'), 'utf8')) as ParityCorpus;
const goldenPath = resolve(corpusDir, 'golden.json');

// The normalization below is mirrored in cmd/edgefetch/hub_parity_test.go (test code only): parse the body, apply
// the case's view, then mask volatile values so both hubs can be compared field by field.
function parseBody(text: string, contentType: string): unknown {
  const trimmed = text.trim();
  const sse = trimmed.startsWith('event:') || trimmed.startsWith('data:');
  if (sse) {
    const data = trimmed.split('\n').find((l) => l.startsWith('data:'));
    if (data) return parseBody(data.slice(5), 'application/json');
  }
  if (contentType.includes('json') || trimmed.startsWith('{') || trimmed.startsWith('[')) {
    try {
      return JSON.parse(trimmed);
    } catch {
      /* not JSON after all */
    }
  }
  return text;
}

function applyView(view: ParityCase['view'], body: unknown): unknown {
  const obj = (body ?? {}) as Record<string, any>;
  switch (view) {
    case 'mcp-tool-names':
      return ((obj.result?.tools ?? []) as Array<{ name: string }>).map((t) => t.name).sort();
    case 'mcp-call': {
      if (obj.error) return { error: obj.error };
      const content = (obj.result?.content ?? []) as Array<{ type: string; text?: string }>;
      return {
        isError: obj.result?.isError === true,
        content: content.map((c) => (c.type === 'text' ? parseBody(c.text ?? '', '') : { type: c.type })),
      };
    }
    case 'openapi-operations': {
      const ops: string[] = [];
      for (const [p, item] of Object.entries((obj.paths ?? {}) as Record<string, Record<string, unknown>>)) {
        for (const m of ['get', 'post', 'put', 'patch', 'delete']) if (item[m]) ops.push(`${m.toUpperCase()} ${p}`);
      }
      return ops.sort();
    }
    default:
      return body;
  }
}

const ID_PATTERN = /[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|[0-9a-f]{16,}/gi;
function mask(value: unknown, volatile: Set<string>): unknown {
  if (typeof value === 'string') return value.replace(ID_PATTERN, '<id>');
  if (Array.isArray(value)) return value.map((v) => mask(v, volatile));
  if (value && typeof value === 'object') {
    const out: Record<string, unknown> = {};
    for (const k of Object.keys(value).sort()) {
      out[k] = volatile.has(k) ? '<volatile>' : mask((value as Record<string, unknown>)[k], volatile);
    }
    return out;
  }
  return value;
}

async function runCase(c: ParityCase): Promise<ParityRecord> {
  const coordinator = new LocalAgentHubCoordinator(':memory:');
  const safeFetch: typeof fetch = async (input, init) => {
    const req = input instanceof Request ? input : new Request(String(input), init);
    const site = corpus.sites[req.url];
    if (!site) return new Response('not found', { status: 404, headers: { 'content-type': 'text/plain' } });
    if (site.noDNS) throw new Error(`getaddrinfo ENOTFOUND ${new URL(req.url).hostname}`);
    // The stand-in node cannot read a PDF, so the corpus says which text a real node finds in it.
    if (site.readByNode && !req.headers.get('accept')?.startsWith('application/pdf')) {
      return new Response(site.readByNode, { headers: { 'content-type': 'text/markdown; charset=utf-8' } });
    }
    return new Response(site.body, { status: site.status ?? 200, headers: { 'content-type': site.contentType } });
  };
  const env = {
    AGENT_HUB: coordinator.asNamespace(),
    CALLER_TOKEN: OWNER,
    EDGEFETCH_DISABLE_UPDATE_CHECK: '1',
    SAFE_FETCH: safeFetch,
    SAFE_PUBLIC_FETCH: safeFetch,
    ...(c.ocrReply !== undefined ? { PDF_OCR_URL: OCR_SERVICE, PDF_OCR_TOKEN: 'parity-ocr-token' } : {}),
  };
  const realFetch = globalThis.fetch;
  globalThis.fetch = async (input, init) =>
    String(input instanceof Request ? input.url : input).startsWith(OCR_SERVICE) ? Response.json(c.ocrReply) : realFetch(input, init);
  const pending: Promise<unknown>[] = [];
  const ctx = { waitUntil: (p: Promise<unknown>) => pending.push(Promise.resolve(p).catch(() => undefined)), passThroughOnException() {} };
  try {
    const headers: Record<string, string> = { authorization: `Bearer ${OWNER}`, accept: 'application/json, text/event-stream' };
    if (c.body !== undefined) headers['content-type'] = 'application/json';
    const res = await hubWorker.fetch(
      new Request(`https://hub.example.com${c.path}`, {
        method: c.method,
        headers,
        ...(c.body !== undefined ? { body: JSON.stringify(c.body) } : {}),
      }),
      env as never,
      ctx as never,
    );
    const text = await res.text();
    while (pending.length > 0) await Promise.all(pending.splice(0, pending.length));
    const contentType = (res.headers.get('content-type') ?? '').split(';')[0]!.trim().toLowerCase();
    const body = mask(applyView(c.view, parseBody(text, contentType)), new Set(corpus.volatileKeys));
    return { status: res.status, contentType, body };
  } finally {
    globalThis.fetch = realFetch;
    coordinator.close();
  }
}

test('hub parity: the Cloudflare hub still answers the shared corpus as recorded in golden.json', async () => {
  const names = new Set<string>();
  const current: Record<string, ParityRecord> = {};
  for (const c of corpus.cases) {
    assert.ok(!names.has(c.name), `duplicate case name ${c.name}`);
    names.add(c.name);
    current[c.name] = await runCase(c);
  }
  const golden = { about: 'Generated by hub/test/hub-parity.test.ts from corpus.json. Do not edit by hand.', cases: current };
  if (process.env.EDGEFETCH_PARITY_UPDATE === '1') {
    writeFileSync(goldenPath, `${JSON.stringify(golden, null, 2)}\n`);
    return;
  }
  const recorded = JSON.parse(readFileSync(goldenPath, 'utf8')) as typeof golden;
  for (const name of names) {
    assert.deepEqual(current[name], recorded.cases[name], `${name}: the Cloudflare hub's answer changed. If intended, regenerate with EDGEFETCH_PARITY_UPDATE=1.`);
  }
  assert.deepEqual(Object.keys(recorded.cases).sort(), [...names].sort(), 'golden.json has cases the corpus no longer lists');
});
