/** Keeps the answers of read-only tool calls for a minute, per user and connected server. */
import type { QueryMcpCallOutput } from './mcp-sanitize';
import type { McpVaultStore } from './mcp-vault';
import { callCoreWasm } from './wasm-bridge';

const MAX_ENTRIES = 256;
const TTL_MS = 60_000;

type CallCache = Map<string, { expiresAt: number; output: QueryMcpCallOutput }>;

let cachesByStore = new WeakMap<object, CallCache>();

export function resetMcpReadCacheForTests(): void {
  cachesByStore = new WeakMap();
}

export interface ReadCacheRequest {
  vaultStore: McpVaultStore;
  userId: string;
  /** Owner of the server. Two people may each have a server with the same slug. */
  ownerId: string;
  serverSlug: string;
  toolName: string;
  arguments: Record<string, unknown>;
  /** Ask the server again, and keep its new answer. */
  refresh?: boolean;
  now: number;
}

async function cacheKey(req: ReadCacheRequest): Promise<string | null> {
  const canonical = callCoreWasm<{ ok: boolean; key?: { preimage: string } }>('mcp_fed_canonical_cache_key', {
    userId: req.ownerId === req.userId ? req.userId : `${req.userId}|${req.ownerId}`,
    serverSlug: req.serverSlug,
    toolName: req.toolName,
    arguments: req.arguments,
  });
  if (!canonical.ok || !canonical.key) return null;
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(canonical.key.preimage));
  return Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, '0')).join('');
}

export async function throughMcpReadCache(
  req: ReadCacheRequest,
  run: () => Promise<QueryMcpCallOutput>,
): Promise<QueryMcpCallOutput> {
  const key = await cacheKey(req);
  if (!key) return run();
  const scope = req.vaultStore.cacheScope ?? req.vaultStore;
  let cache = cachesByStore.get(scope);
  if (!cache) cachesByStore.set(scope, (cache = new Map()));

  const hit = cache.get(key);
  if (hit && hit.expiresAt > req.now && !req.refresh) {
    return { status: hit.output.status, body: { ...hit.output.body, cached: true } };
  }
  const output = await run();
  const { ok, isError, fullySanitized } = output.body;
  if (output.status === 200 && ok === true && isError !== true && fullySanitized !== false) {
    cache.delete(key);
    const oldest = cache.keys().next();
    if (cache.size >= MAX_ENTRIES && !oldest.done) cache.delete(oldest.value);
    cache.set(key, { expiresAt: req.now + TTL_MS, output });
  }
  return output;
}
