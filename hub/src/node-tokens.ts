/**
 * Node tokens issued from the dashboard (`agent_node_tokens` DO SQLite table) — thin WebCrypto + SQLite glue.
 *
 * A node token lets one worker node (one site ID) connect to the hub, like its entry in the `AGENT_TOKENS` secret,
 * but it is created, rotated and revoked from the Fleet tab instead of with `wrangler secret put`.
 *
 * Invariants:
 *  - Only the SHA-256 of a token is stored. The token itself is returned once, by the create call, and never again.
 *  - One token per site ID. Creating a token for a site that has one replaces it (rotation).
 *  - A token is accepted only for its own site ID: a node that also sends `x-agent-site` must send that same ID.
 *  - The shared `AGENT_TOKEN` may not claim a site that has a dashboard token (same rule as for `AGENT_TOKENS`).
 *  - Lookups are cached per isolate (`NODE_TOKEN_CACHE_TTL_MS`, misses for `NODE_TOKEN_MISS_TTL_MS`). Create and
 *    revoke clear the cache in their own isolate and close the site's live socket; other isolates converge within
 *    the TTL.
 */
import { bytesToBase64Url, sha256Base64Url } from './bytes';
import { readNodeAuth } from './auth';
import type { SqlStorageLike } from './oauth';

export const NODE_TOKEN_CACHE_TTL_MS = 30_000;
export const NODE_TOKEN_MISS_TTL_MS = 5_000;
export const NODE_TOKEN_PREFIX = 'efn_';

export const NODE_TOKENS_SQLITE_SCHEMA = `
  CREATE TABLE IF NOT EXISTS agent_node_tokens (
    site_id TEXT PRIMARY KEY,
    token_hash TEXT NOT NULL UNIQUE,
    prefix TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    created_by TEXT NOT NULL
  );
`;

export interface NodeTokenRow {
  siteId: string;
  tokenHash: string;
  /** First characters of the token, shown in the dashboard so an operator can tell tokens apart. */
  prefix: string;
  createdAt: number;
  createdBy: string;
}

export type NodeTokenSummary = Omit<NodeTokenRow, 'tokenHash'>;

/** What the store of dashboard tokens knows about a request. */
export interface NodeTokenLookup {
  /** Site ID whose token hashes to the presented one, if any. */
  matchedSite: string | null;
  /** Whether the site the node names in `x-agent-site` has a dashboard token. */
  hintHasToken: boolean;
}

/** Storage port. Method names match the `AgentHubDO` RPC methods so the stub satisfies it directly. */
export interface NodeTokenStore {
  listNodeTokenRows(): Promise<NodeTokenSummary[]> | NodeTokenSummary[];
  putNodeTokenRow(row: NodeTokenRow): Promise<void> | void;
  deleteNodeTokenRow(siteId: string): Promise<boolean> | boolean;
  lookupNodeToken(tokenHash: string, siteHint: string): Promise<NodeTokenLookup> | NodeTokenLookup;
}

export function createSqliteNodeTokenStore(sql: SqlStorageLike): NodeTokenStore {
  let ready = false;
  const ensure = () => {
    if (ready) return;
    sql.exec(NODE_TOKENS_SQLITE_SCHEMA);
    ready = true;
  };
  return {
    listNodeTokenRows() {
      ensure();
      const rows = sql
        .exec('SELECT site_id, prefix, created_at, created_by FROM agent_node_tokens ORDER BY site_id')
        .toArray() as Array<Record<string, unknown>>;
      return rows.map((r) => ({
        siteId: String(r.site_id),
        prefix: String(r.prefix),
        createdAt: Number(r.created_at),
        createdBy: String(r.created_by),
      }));
    },
    putNodeTokenRow(row) {
      ensure();
      sql.exec(
        `INSERT INTO agent_node_tokens (site_id, token_hash, prefix, created_at, created_by) VALUES (?, ?, ?, ?, ?)
         ON CONFLICT(site_id) DO UPDATE SET token_hash = excluded.token_hash, prefix = excluded.prefix,
           created_at = excluded.created_at, created_by = excluded.created_by`,
        row.siteId,
        row.tokenHash,
        row.prefix,
        row.createdAt,
        row.createdBy,
      );
    },
    deleteNodeTokenRow(siteId) {
      ensure();
      const before = sql.exec('SELECT 1 FROM agent_node_tokens WHERE site_id = ?', siteId).toArray().length;
      sql.exec('DELETE FROM agent_node_tokens WHERE site_id = ?', siteId);
      return before > 0;
    },
    lookupNodeToken(tokenHash, siteHint) {
      ensure();
      const hit = sql.exec('SELECT site_id FROM agent_node_tokens WHERE token_hash = ?', tokenHash).toArray()[0] as
        | Record<string, unknown>
        | undefined;
      const hintHasToken =
        siteHint !== '' && sql.exec('SELECT 1 FROM agent_node_tokens WHERE site_id = ?', siteHint).toArray().length > 0;
      return { matchedSite: hit ? String(hit.site_id) : null, hintHasToken };
    },
  };
}

/** A new token: `efn_` + 32 random bytes in base64url (47 characters). */
export async function generateNodeToken(): Promise<{ token: string; tokenHash: string; prefix: string }> {
  const token = NODE_TOKEN_PREFIX + bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)));
  return { token, tokenHash: await sha256Base64Url(token), prefix: token.slice(0, NODE_TOKEN_PREFIX.length + 6) };
}

const lookupCache = new Map<string, { value: NodeTokenLookup; expiresAt: number }>();

export function clearNodeTokenCache(): void {
  lookupCache.clear();
}

/**
 * Looks up a presented token through the per-isolate cache. Never throws: on store failure, fails closed for any
 * named site hint so a transient DO error cannot downgrade a dedicated-token site to the shared token.
 */
export async function lookupNodeTokenCached(
  store: NodeTokenStore,
  presented: string,
  siteHint: string,
  now: number = Date.now(),
): Promise<NodeTokenLookup> {
  const tokenHash = await sha256Base64Url(presented);
  const key = `${tokenHash}\n${siteHint}`;
  const cached = lookupCache.get(key);
  if (cached && cached.expiresAt > now) return cached.value;
  let value: NodeTokenLookup;
  try {
    const raw = (await store.lookupNodeToken(tokenHash, siteHint)) as Partial<NodeTokenLookup> | null | undefined;
    // A hub without the table (or a stub without the method) answers nothing: that is "no dashboard token".
    value = {
      matchedSite: typeof raw?.matchedSite === 'string' ? raw.matchedSite : null,
      hintHasToken: raw?.hintHasToken === true,
    };
  } catch {
    return { matchedSite: null, hintHasToken: siteHint.trim() !== '' };
  }
  if (lookupCache.size > 1_000) lookupCache.clear();
  const ttl = value.matchedSite || value.hintHasToken ? NODE_TOKEN_CACHE_TTL_MS : NODE_TOKEN_MISS_TTL_MS;
  lookupCache.set(key, { value, expiresAt: now + ttl });
  return value;
}

export type NodeRouteAuthResult =
  | {
      ok: true;
      siteId: string;
      jobId: string;
      jobNonce: string;
      validJobHeaders: boolean;
      verifiedIp: string;
      selectedShard: string;
    }
  | {
      ok: false;
      reason?: string;
      authLog: boolean;
      siteHint: string;
      tokenHint: string;
    };

/**
 * The node gate for `/agent/ws`, `/agent/reply`, `/agent/relay-*` and `/agent/artifacts/*`. The store is asked only if
 * the token of a site from `AGENT_TOKENS` does not already let the node in. Returns Go-validated job headers, verified
 * IP, shard selection, and auth-log metadata from the same `node_auth` call.
 */
export async function authorizeNodeRoute(
  request: Request,
  env: { AGENT_TOKEN?: string; AGENT_TOKENS?: string; EDGEFETCH_AGENT_AUTH_LOG?: string },
  store?: NodeTokenStore,
  shardNames?: string[],
): Promise<NodeRouteAuthResult> {
  let auth = readNodeAuth(request, env, undefined, shardNames);
  if (auth.decision.needsLookup) {
    const issued = store ? await lookupNodeTokenCached(store, auth.token, auth.siteHint) : { matchedSite: null, hintHasToken: false };
    auth = readNodeAuth(request, env, issued, shardNames);
  }
  if (auth.decision.ok) {
    return {
      ok: true,
      siteId: auth.decision.siteId ?? '',
      jobId: auth.jobId ?? '',
      jobNonce: auth.jobNonce ?? '',
      validJobHeaders: Boolean(auth.validJobHeaders),
      verifiedIp: auth.verifiedIp ?? '',
      selectedShard: auth.selectedShard ?? shardNames?.[0] ?? '',
    };
  }
  return {
    ok: false,
    reason: auth.decision.reason,
    authLog: Boolean(auth.authLog),
    siteHint: auth.siteHint,
    tokenHint: auth.tokenHint ?? 'none',
  };
}
