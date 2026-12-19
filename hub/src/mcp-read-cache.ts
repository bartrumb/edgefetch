/** Keeps the answers of read-only tool calls for a minute. Go says which answers may be kept, and under what key. */
import { sha256Hex } from './bytes';
import type { QueryMcpCallOutput } from './mcp-sanitize';
import type { McpVaultStore } from './mcp-vault';

const MAX_ENTRIES = 256;
const TTL_MS = 60_000;

type CallCache = Map<string, { expiresAt: number; output: QueryMcpCallOutput }>;

let cachesByStore = new WeakMap<object, CallCache>();

export function resetMcpReadCacheForTests(): void {
  cachesByStore = new WeakMap();
}

interface ReadCacheRequest {
  vaultStore: McpVaultStore;
  /** Names the caller, the server, the tool and its arguments. */
  key: string;
  /** Ask the server again, and keep its new answer. */
  refresh: boolean;
  now: number;
}

export async function throughMcpReadCache(
  req: ReadCacheRequest,
  run: () => Promise<QueryMcpCallOutput>,
): Promise<QueryMcpCallOutput> {
  const key = await sha256Hex(req.key);
  const scope = req.vaultStore.cacheScope ?? req.vaultStore;
  let cache = cachesByStore.get(scope);
  if (!cache) cachesByStore.set(scope, (cache = new Map()));

  const hit = cache.get(key);
  if (hit && hit.expiresAt > req.now && !req.refresh) {
    return { status: hit.output.status, body: { ...hit.output.body, cached: true } };
  }
  const output = await run();
  if (output.mayKeep) {
    cache.delete(key);
    const oldest = cache.keys().next();
    if (cache.size >= MAX_ENTRIES && !oldest.done) cache.delete(oldest.value);
    cache.set(key, { expiresAt: req.now + TTL_MS, output });
  }
  return output;
}
