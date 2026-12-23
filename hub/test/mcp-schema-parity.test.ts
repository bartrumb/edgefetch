// MCP tool schema parity.
//
// Both hubs read the canonical tool definitions from docs/mcp-tools.json. This suite verifies that the Worker's
// live `tools/list` response matches docs/mcp-tools.json (names, order, inputSchema property paths, and required
// description mentions), while internal/hub/mcp_tools_parity_test.go verifies the Go hub's `tools/list` against
// the same file.
import assert from 'node:assert/strict';
import test from 'node:test';
import { buildCanonicalMcpToolSchemas, MCP_TOOL_SCHEMAS } from './support/mcp-tools.ts';
import type { McpServerDeps } from '../src/mcp-call.ts';
import { handleMcpRequest } from '../src/mcp.ts';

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

type JsonSchemaish = {
  type?: unknown;
  description?: string;
  properties?: Record<string, JsonSchemaish>;
  items?: JsonSchemaish;
};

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

test('MCP schema parity: Worker tools/list matches canonical docs/mcp-tools.json', async () => {
  const owner = 'test-caller-secret-0123456789abcdef';
  const unreachable = async (): Promise<never> => {
    throw new Error('tools/list must not execute any tool handler');
  };
  const mcpResp = await handleMcpRequest(
    new Request('https://hub.example/mcp', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${owner}`,
        'content-type': 'application/json',
        accept: 'application/json, text/event-stream',
        'mcp-protocol-version': '2025-03-26',
      },
      body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/list' }),
    }),
    new URL('https://hub.example/mcp'),
    {
      ownerSecret: owner,
      listFleet: unreachable,
      executeFetch: unreachable,
      executeScrape: unreachable,
      executeExtract: unreachable,
      executeMap: unreachable,
      executeCrawl: unreachable,
      executeSearch: unreachable,
      searchCollection: unreachable,
      executeInteract: unreachable,
      readArtifact: unreachable,
      searchArtifact: unreachable,
      executeJobs: unreachable,
      findExtractors: () => {
        throw new Error('tools/list must not execute any tool handler');
      },
      executeCompany: unreachable,
      executeSalaries: unreachable,
      executeCatalog: unreachable,
      executeAgent: unreachable,
      discoverMcps: unreachable,
      executeQueryMcp: unreachable,
    } as unknown as McpServerDeps,
  );
  assert.equal(mcpResp.status, 200);
  const body = (await mcpResp.json()) as {
    result: { tools: Array<{ name: string; description?: string; inputSchema: JsonSchemaish }> };
  };
  const served = body.result.tools;
  const canonical = buildCanonicalMcpToolSchemas();

  assert.deepEqual(
    served.map((t) => t.name),
    canonical.map((t) => t.name),
    'Worker tools/list order must match docs/mcp-tools.json',
  );

  const servedByName = new Map(served.map((t) => [t.name, t]));
  for (const tool of canonical) {
    const got = servedByName.get(tool.name);
    assert.ok(got, `Worker tools/list missing tool "${tool.name}"`);
    assert.deepEqual(
      schemaPropertyPaths(got.inputSchema),
      schemaPropertyPaths(tool.inputSchema as JsonSchemaish),
      `Worker schema property paths drifted for tool "${tool.name}"`,
    );
  }

  for (const [key, terms] of Object.entries(REQUIRED_MENTIONS)) {
    const [toolName, prop] = key.split('.') as [string, string | undefined];
    const servedTool = servedByName.get(toolName);
    assert.ok(servedTool, `Worker tools/list missing "${toolName}" for required mention check`);
    const text = prop
      ? String(servedTool.inputSchema.properties?.[prop]?.description ?? '')
      : String(servedTool.description ?? '');
    for (const term of terms) {
      assert.ok(text.includes(term), `Worker tools/list ${key} description must mention "${term}"`);
    }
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

test('MCP schema portability: no JSON Schema type arrays in tool input properties and search.rerank uses anyOf', () => {
  const canonical = buildCanonicalMcpToolSchemas();
  for (const tool of canonical) {
    const check = (node: unknown, path: string): void => {
      if (!node || typeof node !== 'object') return;
      if (Array.isArray(node)) {
        node.forEach((item, i) => check(item, `${path}[${i}]`));
        return;
      }
      const obj = node as Record<string, unknown>;
      assert.equal(Array.isArray(obj.type), false, `${path}.type must not be a JSON Schema type array (use anyOf for multi-client portability)`);
      for (const [k, v] of Object.entries(obj)) check(v, `${path}.${k}`);
    };
    check(tool.inputSchema, tool.name);
  }
  const rerank = (MCP_TOOL_SCHEMAS.search as JsonSchemaish).properties?.rerank as { anyOf?: Array<{ type?: string }>; type?: unknown } | undefined;
  assert.deepEqual(rerank?.anyOf, [{ type: 'boolean' }, { type: 'string' }]);
  assert.equal(rerank?.type, undefined);
});
