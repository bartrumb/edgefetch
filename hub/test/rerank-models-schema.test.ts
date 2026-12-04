import assert from 'node:assert/strict';
import test from 'node:test';

import { MCP_TOOL_SCHEMAS } from '../src/mcp';
import { callCoreWasm } from '../src/wasm-bridge';

test('search rerank schema description lists every model Go accepts', () => {
  const { models } = callCoreWasm<{ models: string[] }>('rerank_models', {});
  assert.ok(models.length > 0);
  const description = String(MCP_TOOL_SCHEMAS.search.properties.rerank?.description ?? '');
  for (const model of models) {
    assert.ok(description.includes(`"${model}"`), `rerank description is missing "${model}"`);
  }
});

test('voyage rerank aliases resolve to the mongodb slugs through the Go engine', () => {
  for (const [alias, canonical] of [
    ['voyage/rerank-2.5', 'mongodb/rerank-2.5'],
    ['voyage/rerank-2.5-lite', 'mongodb/rerank-2.5-lite'],
    ['voyageai/rerank-2.5', 'mongodb/rerank-2.5'],
    ['voyageai/rerank-2.5-lite', 'mongodb/rerank-2.5-lite'],
  ]) {
    const choice = callCoreWasm<{ model: string }>('rerank_choose', { option: alias, operatorDefault: '' });
    assert.equal(choice.model, canonical, alias);
  }
});
