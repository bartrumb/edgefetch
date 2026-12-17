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
import { authorizeAgent, extractAgentCredentials, MIN_TOKEN_LENGTH, SITE_ID_PATTERN, type AgentAuthResult } from './auth';
import type { SqlStorageLike } from './oauth';

export const NODE_TOKEN_CACHE_TTL_MS = 30_000;
export const NODE_TOKEN_MISS_TTL_MS = 5_000;
export const NODE_TOKEN_PREFIX = 'efn_';
export const MAX_NODE_TOKENS = 200;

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

/** In-memory store for tests. */
export function createMemoryNodeTokenStore(): NodeTokenStore & { rows: Map<string, NodeTokenRow> } {
  const rows = new Map<string, NodeTokenRow>();
  return {
    rows,
    listNodeTokenRows: () =>
      [...rows.values()].sort((a, b) => a.siteId.localeCompare(b.siteId)).map(({ tokenHash: _h, ...rest }) => rest),
    putNodeTokenRow: (row) => {
      rows.set(row.siteId, row);
    },
    deleteNodeTokenRow: (siteId) => rows.delete(siteId),
    lookupNodeToken: (tokenHash, siteHint) => {
      let matchedSite: string | null = null;
      for (const r of rows.values()) if (r.tokenHash === tokenHash) matchedSite = r.siteId;
      return { matchedSite, hintHasToken: siteHint !== '' && rows.has(siteHint) };
    },
  };
}

export function normalizeNodeSiteId(raw: unknown): string | null {
  if (typeof raw !== 'string') return null;
  const s = raw.trim().toLowerCase();
  return SITE_ID_PATTERN.test(s) ? s : null;
}

function base64Url(bytes: Uint8Array): string {
  let bin = '';
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

export async function hashNodeToken(token: string): Promise<string> {
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(token));
  return base64Url(new Uint8Array(digest));
}

/** A new token: `efn_` + 32 random bytes in base64url (47 characters, well over MIN_TOKEN_LENGTH). */
export async function generateNodeToken(): Promise<{ token: string; tokenHash: string; prefix: string }> {
  const token = NODE_TOKEN_PREFIX + base64Url(crypto.getRandomValues(new Uint8Array(32)));
  if (token.length < MIN_TOKEN_LENGTH) throw new Error('node token too short');
  return { token, tokenHash: await hashNodeToken(token), prefix: token.slice(0, NODE_TOKEN_PREFIX.length + 6) };
}

const lookupCache = new Map<string, { value: NodeTokenLookup; expiresAt: number }>();

export function clearNodeTokenCache(): void {
  lookupCache.clear();
}

/** Looks up a presented token through the per-isolate cache. Never throws: a store failure counts as "no token". */
export async function lookupNodeTokenCached(
  store: NodeTokenStore,
  presented: string,
  siteHint: string,
  now: number = Date.now(),
): Promise<NodeTokenLookup> {
  const tokenHash = await hashNodeToken(presented);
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
    return { matchedSite: null, hintHasToken: false };
  }
  if (lookupCache.size > 1_000) lookupCache.clear();
  const ttl = value.matchedSite || value.hintHasToken ? NODE_TOKEN_CACHE_TTL_MS : NODE_TOKEN_MISS_TTL_MS;
  lookupCache.set(key, { value, expiresAt: now + ttl });
  return value;
}

/**
 * The node gate for `/agent/ws`, `/agent/reply` and `/agent/artifacts/*`: the `AGENT_TOKENS` / `AGENT_TOKEN` secrets
 * plus the tokens issued from the dashboard. The store is only consulted when the secrets alone do not let the node in,
 * or when the shared `AGENT_TOKEN` is set (to check that the site it claims has no dedicated token).
 */
export async function authorizeAgentRequest(
  request: Request,
  env: { AGENT_TOKEN?: string; AGENT_TOKENS?: string },
  store?: NodeTokenStore,
): Promise<AgentAuthResult> {
  if (!store) return authorizeAgent(request, env);
  const { token, siteHint } = extractAgentCredentials(request);
  if (!token) return { ok: false, reason: 'no_token' };
  if (!env.AGENT_TOKEN) {
    const fromSecrets = authorizeAgent(request, env);
    if (fromSecrets.ok) return fromSecrets;
  }
  const lookup = await lookupNodeTokenCached(store, token, siteHint);
  return authorizeAgent(request, env, lookup);
}
