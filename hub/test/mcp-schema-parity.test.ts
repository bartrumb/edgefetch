// MCP tool schema parity (v2.8.45 #4).
//
// The Cloudflare hub's `MCP_TOOL_SCHEMAS` (hub/src/mcp.ts) and the Go hub's `buildMCPCanonicalToolDefinitions()`
// (internal/hub/mcp_tools.go) must declare the same tools and the same input properties. This file records the
// TypeScript side as a contract in test/fixtures/hub-parity/mcp-tool-schemas.json and fails when the two disagree;
// internal/hub/mcp_tools_parity_test.go checks the Go definitions against the same file. A schema change on either
// side therefore fails CI until both sides (and the fixture) move together.
//
// After an intended TS schema change, regenerate with EDGEFETCH_PARITY_UPDATE=1, then update the Go definitions
// until `go test ./internal/hub -run TestMCPToolSchemaParity` passes.
import assert from 'node:assert/strict';
import { readFileSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { buildCanonicalMcpToolSchemas, handleMcpRequest, MCP_TOOL_SCHEMAS } from '../src/mcp.ts';
import { executeInteractCall } from '../src/scrape.ts';

const hubDir = process.env.EDGEFETCH_HUB_ROOT ?? process.cwd();
const contractPath = resolve(hubDir, 'test', 'fixtures', 'hub-parity', 'mcp-tool-schemas.json');

interface ParityContract {
  about: string;
  tools: Record<string, string[]>;
  requiredMentions: Record<string, string[]>;
}

/**
 * Facts both hubs must state in their schema text, keyed by `<tool>` (tool description) or `<tool>.<property>`
 * (property description): the jobs result fields agents rely on to read a 0 correctly, and the accepted rerank models.
 */
const REQUIRED_MENTIONS: Record<string, string[]> = {
  jobs: ['coverage', 'complete', 'boardSource'],
  'search.rerank': [
    'cohere/rerank-5-fast',
    'cohere/rerank-5-pro',
    'cohere/rerank-4-fast',
    'cohere/rerank-4-pro',
    'cohere/rerank-v3.5',
    'mongodb/rerank-2.5',
    'mongodb/rerank-2.5-lite',
    'voyage/',
    'voyageai/',
  ],
};

function mentionText(key: string): string {
  const [tool, prop] = key.split('.') as [string, string | undefined];
  if (prop) {
    const p = (MCP_TOOL_SCHEMAS[tool] as JsonSchemaish & { properties?: Record<string, { description?: string }> }).properties?.[prop];
    return String((p as { description?: string } | undefined)?.description ?? '');
  }
  return String(buildCanonicalMcpToolSchemas().find((t) => t.name === tool)?.description ?? '');
}

type JsonSchemaish = { type?: unknown; properties?: Record<string, JsonSchemaish>; items?: JsonSchemaish };

/** Top-level property names plus one level of nesting (`obj.key`, `arr[].key`); mirrored in the Go parity test. */
function schemaPropertyPaths(schema: JsonSchemaish): string[] {
  const out: string[] = [];
  for (const [key, prop] of Object.entries(schema.properties ?? {})) {
    out.push(key);
    if (prop.type === 'object' && prop.properties) {
      for (const sub of Object.keys(prop.properties)) out.push(`${key}.${sub}`);
    }
    if (prop.type === 'array' && prop.items?.properties) {
      for (const sub of Object.keys(prop.items.properties)) out.push(`${key}[].${sub}`);
    }
  }
  return out.sort();
}

function currentContract(): ParityContract {
  const tools: Record<string, string[]> = {};
  for (const name of Object.keys(MCP_TOOL_SCHEMAS).sort()) {
    tools[name] = schemaPropertyPaths(MCP_TOOL_SCHEMAS[name] as JsonSchemaish);
  }
  return {
    about:
      'MCP tool input-schema contract recorded from hub/src/mcp.ts MCP_TOOL_SCHEMAS by hub/test/mcp-schema-parity.test.ts ' +
      '(EDGEFETCH_PARITY_UPDATE=1 regenerates it). internal/hub/mcp_tools_parity_test.go holds the Go hub tools/list to it.',
    tools,
    requiredMentions: REQUIRED_MENTIONS,
  };
}

test('MCP schema parity: MCP_TOOL_SCHEMAS matches the recorded Go/TS contract', () => {
  const current = currentContract();
  if (process.env.EDGEFETCH_PARITY_UPDATE === '1') {
    writeFileSync(contractPath, `${JSON.stringify(current, null, 2)}\n`);
  }
  const recorded = JSON.parse(readFileSync(contractPath, 'utf8')) as ParityContract;
  assert.deepEqual(
    current.tools,
    recorded.tools,
    'MCP_TOOL_SCHEMAS drifted from test/fixtures/hub-parity/mcp-tool-schemas.json. Regenerate with EDGEFETCH_PARITY_UPDATE=1 ' +
      'and update buildMCPCanonicalToolDefinitions() in internal/hub/mcp_tools.go to match.',
  );
  assert.deepEqual(current.requiredMentions, recorded.requiredMentions, 'requiredMentions drifted; regenerate with EDGEFETCH_PARITY_UPDATE=1');
  for (const [key, terms] of Object.entries(REQUIRED_MENTIONS)) {
    const text = mentionText(key);
    for (const term of terms) assert.ok(text.includes(term), `MCP_TOOL_SCHEMAS ${key} description must mention "${term}"`);
  }
});

test('interact schema: declares includeScreenshots, actions[].screenshot, actions[].fullPage and the screenshot action', () => {
  const interact = MCP_TOOL_SCHEMAS.interact as JsonSchemaish & { additionalProperties?: unknown };
  assert.equal(interact.additionalProperties, false, 'interact keeps additionalProperties:false, so every accepted field must be declared');
  assert.equal(interact.properties?.includeScreenshots?.type, 'boolean');
  const action = interact.properties?.actions?.items as JsonSchemaish & { additionalProperties?: unknown };
  assert.equal(action.additionalProperties, false);
  assert.equal(action.properties?.screenshot?.type, 'boolean');
  assert.equal(action.properties?.fullPage?.type, 'boolean');
  const typeEnum = (action.properties?.type as { enum?: string[] }).enum ?? [];
  assert.ok(typeEnum.includes('screenshot'), `actions[].type enum must include "screenshot", got ${JSON.stringify(typeEnum)}`);
});

test('interact schema: declares actions[].direction (up|down) for scroll', () => {
  const interact = MCP_TOOL_SCHEMAS.interact as JsonSchemaish;
  const action = interact.properties?.actions?.items as JsonSchemaish;
  const direction = action.properties?.direction as { type?: string; enum?: string[] } | undefined;
  assert.equal(direction?.type, 'string', 'scroll direction is forwarded by normalizeInteractActions, so the closed action schema must declare it');
  assert.deepEqual([...(direction?.enum ?? [])].sort(), ['down', 'up']);
});

function makeMockBucket() {
  const r2Map = new Map<string, { bytes: Uint8Array; customMetadata?: Record<string, string> }>();
  const bucket = {
    head: async (k: string) => {
      const found = r2Map.get(k);
      return found ? { key: k, size: found.bytes.byteLength, uploaded: new Date(), customMetadata: found.customMetadata } : null;
    },
    put: async (k: string, val: Uint8Array, opts?: { customMetadata?: Record<string, string> }) => {
      const rec = { bytes: new Uint8Array(val), customMetadata: opts?.customMetadata };
      r2Map.set(k, rec);
      return rec;
    },
  };
  return { bucket, r2Map };
}

test('interact actionScreenshots: stored as R2 refs and dropped from compact MCP output like screenshotBase64', async () => {
  const { bucket, r2Map } = makeMockBucket();
  // Synthetic PNG and JPEG payloads (magic bytes + filler), large enough to blow up MCP text if inlined.
  const png = Buffer.concat([Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]), Buffer.alloc(90_000, 0x11)]);
  const jpeg = Buffer.concat([Buffer.from([0xff, 0xd8, 0xff, 0xe0]), Buffer.alloc(90_000, 0x22)]);
  const shots = [png.toString('base64'), jpeg.toString('base64')];

  const interactRes = await executeInteractCall({
    payload: {
      url: 'https://example.com/',
      includeScreenshots: true,
      actions: [{ type: 'observe', screenshot: true }, { type: 'screenshot', fullPage: true }],
    },
    env: { ARTIFACTS: bucket as unknown as R2Bucket },
    userId: 'user_synthetic',
    executeHubFetch: async () => ({
      status: 200,
      via: 'agent:site-test',
      bodyText: JSON.stringify({
        results: [
          {
            id: 'interact-1',
            url: 'https://example.com/',
            finalUrl: 'https://example.com/',
            status: 200,
            outcome: 'ok',
            contentType: 'text/html',
            body: '<html><head><title>Example</title></head><body><main><h1>Example Domain</h1></main></body></html>',
            actionScreenshots: shots,
          },
        ],
      }),
    }),
  });
  assert.equal(interactRes.status, 200);
  const body = interactRes.body as Record<string, unknown>;
  assert.deepEqual(body.actionScreenshots, shots, 'REST /v1/interact keeps inline actionScreenshots for SDK compatibility');
  const refs = body.actionScreenshotArtifacts as Array<{ artifactId: string; mimeType: string; bytes: number }>;
  assert.ok(Array.isArray(refs), 'interact must return actionScreenshotArtifacts when R2 is bound');
  assert.equal(refs.length, 2);
  assert.match(refs[0]!.artifactId, /^[0-9a-f]{64}$/);
  assert.equal(refs[0]!.mimeType, 'image/png');
  assert.equal(refs[0]!.bytes, png.byteLength);
  assert.equal(refs[1]!.mimeType, 'image/jpeg');
  assert.equal(refs[1]!.bytes, jpeg.byteLength);
  for (const ref of refs) {
    assert.ok(
      [...r2Map.keys()].some((k) => k.startsWith('private/user_synthetic/tmp/sha256/') && k.includes(ref.artifactId)),
      `action screenshot ${ref.artifactId} must be stored under private/<userId>/tmp/sha256/`,
    );
  }

  const owner = 'test-caller-secret-0123456789abcdef';
  const mcpResp = await handleMcpRequest(
    new Request('https://hub.example/mcp', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${owner}`,
        'content-type': 'application/json',
        accept: 'application/json, text/event-stream',
        'mcp-protocol-version': '2025-03-26',
      },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 1,
        method: 'tools/call',
        params: { name: 'interact', arguments: { url: 'https://example.com/', includeScreenshots: true } },
      }),
    }),
    new URL('https://hub.example/mcp'),
    {
      ownerSecret: owner,
      allowedTargets: ['auto', 'agent', 'container'],
      defaultTarget: 'auto',
      executeFetch: async () => ({ status: 200, via: 'hub', bodyText: '{}' }),
      executeInteract: async () => interactRes,
    },
  );
  assert.equal(mcpResp.status, 200);
  const mcpJson = (await mcpResp.json()) as { result: { content: Array<{ type: string; text: string }> } };
  const text = mcpJson.result.content[0]!.text;
  assert.ok(text.length < 4_000, `expected compact MCP interact JSON, got ${text.length} chars`);
  const parsed = JSON.parse(text) as Record<string, unknown>;
  assert.equal(parsed.actionScreenshots, undefined, 'MCP interact text must omit inline actionScreenshots once stored in R2');
  assert.deepEqual(parsed.actionScreenshotArtifacts, refs);
  assert.match(String(parsed.actionScreenshotsNote ?? ''), /read_artifact/);
});

test('interact actionScreenshots: MCP keeps inline screenshots when R2 storage was unavailable', async () => {
  const owner = 'test-caller-secret-0123456789abcdef';
  const inline = { ok: true, actions: [], actionScreenshots: ['iVBORw0KGgo='] };
  const mcpResp = await handleMcpRequest(
    new Request('https://hub.example/mcp', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${owner}`,
        'content-type': 'application/json',
        accept: 'application/json, text/event-stream',
        'mcp-protocol-version': '2025-03-26',
      },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 2,
        method: 'tools/call',
        params: { name: 'interact', arguments: { url: 'https://example.com/', includeScreenshots: true } },
      }),
    }),
    new URL('https://hub.example/mcp'),
    {
      ownerSecret: owner,
      allowedTargets: ['auto', 'agent', 'container'],
      defaultTarget: 'auto',
      executeFetch: async () => ({ status: 200, via: 'hub', bodyText: '{}' }),
      executeInteract: async () => ({ status: 200, via: 'hub', body: inline }),
    },
  );
  const mcpJson = (await mcpResp.json()) as { result: { content: Array<{ type: string; text: string }> } };
  const parsed = JSON.parse(mcpJson.result.content[0]!.text) as Record<string, unknown>;
  assert.deepEqual(parsed.actionScreenshots, inline.actionScreenshots, 'without refs the screenshots must not be silently dropped');
});
