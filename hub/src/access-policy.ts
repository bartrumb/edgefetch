/**
 * Global + per-user tool / route / MCP-server access policy (`access_policies`, `mcp_server_shares` DO SQLite tables)
 * — thin SQLite + cache glue.
 *
 * Rule validation/canonicalization, precedence evaluation, tool filtering, share listing, and shared-ref resolution
 * live in Go (`internal/mcpfed/access_policy.go`) behind the `access_policy_*` WASM ops. Semantics (see the Go file):
 *  - subject-specific beats "*"; exact resource beats "*" prefix (longer prefix beats shorter); deny beats allow.
 *  - Defaults: tool:/route: ALLOW, mcp_server: DENY.
 *  - role "owner" bypasses tool:/route: policy (anti-lockout) but NOT mcp_server: access.
 *  - Shares are allow grants on `mcp_server:<owner>/<slug>`; an explicit user-specific deny still revokes a "*" share.
 *  - Shared servers never expose credentials: callers get name/slug/tools, and federation loads the owner's row
 *    server-side (`resolveMcpServerForCaller`).
 *
 * Snapshot cache: rules+shares are cached per isolate for ACCESS_POLICY_CACHE_TTL_MS and cleared by every write
 * made through this module; other isolates converge within the TTL.
 */
import type { HubEventInput } from './activity-log';
import type {
  CachedMcpToolSchema,
  McpVaultStore,
  StoredMcpServerRow,
} from './mcp-vault';
import type { SqlStorageLike, UserRole } from './oauth';
import { callCoreWasm } from './wasm-bridge';

export const ACCESS_POLICY_CACHE_TTL_MS = 10_000;

export const ACCESS_POLICY_SQLITE_SCHEMA = `
  CREATE TABLE IF NOT EXISTS access_policies (
    subject TEXT NOT NULL,
    resource TEXT NOT NULL,
    effect TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    updated_by TEXT NOT NULL,
    PRIMARY KEY (subject, resource)
  );
  CREATE TABLE IF NOT EXISTS mcp_server_shares (
    owner_user_id TEXT NOT NULL,
    slug TEXT NOT NULL,
    subject TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (owner_user_id, slug, subject)
  );
  CREATE INDEX IF NOT EXISTS idx_mcp_server_shares_subject ON mcp_server_shares(subject);
`;

export type AccessEffect = 'allow' | 'deny';

export interface AccessPolicyRuleRow {
  subject: string;
  resource: string;
  effect: AccessEffect;
  updatedAt: number;
  updatedBy: string;
}

export interface McpServerShareRow {
  ownerUserId: string;
  slug: string;
  subject: string;
  createdAt: number;
}

/** Storage port; method names let an `AgentHubDO` stub with matching RPC methods satisfy it directly. */
export interface AccessPolicyStore {
  listAccessPolicyRules(): Promise<AccessPolicyRuleRow[]> | AccessPolicyRuleRow[];
  putAccessPolicyRule(row: AccessPolicyRuleRow): Promise<void> | void;
  deleteAccessPolicyRule(subject: string, resource: string): Promise<boolean> | boolean;
  listMcpServerShares(): Promise<McpServerShareRow[]> | McpServerShareRow[];
  putMcpServerShare(row: McpServerShareRow): Promise<void> | void;
  deleteMcpServerShare(ownerUserId: string, slug: string, subject: string): Promise<boolean> | boolean;
}

export interface AccessCallerContext {
  userId: string;
  role: UserRole | string;
}

export interface RouteDecision {
  allowed: boolean;
  reason: string;
  /** The `/v1` path that the rules are about, or '' if they are not about this one. */
  path: string;
}

export type AccessPolicyFailure = { ok: false; status: number; error: string; message: string };

export function createSqliteAccessPolicyStore(sql: SqlStorageLike): AccessPolicyStore {
  return {
    listAccessPolicyRules(): AccessPolicyRuleRow[] {
      return sql
        .exec<{ subject: string; resource: string; effect: string; updated_at: number; updated_by: string }>(
          'SELECT subject, resource, effect, updated_at, updated_by FROM access_policies ORDER BY subject ASC, resource ASC',
        )
        .toArray()
        .map((r) => ({
          subject: String(r.subject),
          resource: String(r.resource),
          effect: r.effect === 'deny' ? 'deny' : 'allow',
          updatedAt: Number(r.updated_at),
          updatedBy: String(r.updated_by),
        }));
    },
    putAccessPolicyRule(row: AccessPolicyRuleRow): void {
      sql.exec(
        'INSERT OR REPLACE INTO access_policies (subject, resource, effect, updated_at, updated_by) VALUES (?, ?, ?, ?, ?)',
        row.subject,
        row.resource,
        row.effect,
        row.updatedAt,
        row.updatedBy,
      );
    },
    deleteAccessPolicyRule(subject: string, resource: string): boolean {
      const existed = sql
        .exec<{ n: number }>('SELECT COUNT(*) AS n FROM access_policies WHERE subject = ? AND resource = ?', subject, resource)
        .toArray()[0];
      sql.exec('DELETE FROM access_policies WHERE subject = ? AND resource = ?', subject, resource);
      return Number(existed?.n ?? 0) > 0;
    },
    listMcpServerShares(): McpServerShareRow[] {
      return sql
        .exec<{ owner_user_id: string; slug: string; subject: string; created_at: number }>(
          'SELECT owner_user_id, slug, subject, created_at FROM mcp_server_shares ORDER BY owner_user_id ASC, slug ASC, subject ASC',
        )
        .toArray()
        .map((r) => ({
          ownerUserId: String(r.owner_user_id),
          slug: String(r.slug),
          subject: String(r.subject),
          createdAt: Number(r.created_at),
        }));
    },
    putMcpServerShare(row: McpServerShareRow): void {
      sql.exec(
        'INSERT OR REPLACE INTO mcp_server_shares (owner_user_id, slug, subject, created_at) VALUES (?, ?, ?, ?)',
        row.ownerUserId,
        row.slug,
        row.subject,
        row.createdAt,
      );
    },
    deleteMcpServerShare(ownerUserId: string, slug: string, subject: string): boolean {
      const existed = sql
        .exec<{ n: number }>(
          'SELECT COUNT(*) AS n FROM mcp_server_shares WHERE owner_user_id = ? AND slug = ? AND subject = ?',
          ownerUserId,
          slug,
          subject,
        )
        .toArray()[0];
      sql.exec('DELETE FROM mcp_server_shares WHERE owner_user_id = ? AND slug = ? AND subject = ?', ownerUserId, slug, subject);
      return Number(existed?.n ?? 0) > 0;
    },
  };
}

interface PolicySnapshot {
  expiresAt: number;
  rules: Array<{ subject: string; resource: string; effect: AccessEffect }>;
  shares: Array<{ ownerUserId: string; slug: string; subject: string }>;
}

const MAX_STRING_CACHE_ENTRIES = 32;
let objectSnapshotCache = new WeakMap<object, PolicySnapshot>();
const stringSnapshotCache = new Map<string, PolicySnapshot>();
let snapshotGeneration = 0;

function getCachedSnapshot(key: string | object): PolicySnapshot | undefined {
  return typeof key === 'string' ? stringSnapshotCache.get(key) : objectSnapshotCache.get(key);
}

function setCachedSnapshot(key: string | object, snap: PolicySnapshot): void {
  if (typeof key === 'string') {
    if (stringSnapshotCache.has(key)) {
      stringSnapshotCache.delete(key);
    } else if (stringSnapshotCache.size >= MAX_STRING_CACHE_ENTRIES) {
      const oldest = stringSnapshotCache.keys().next().value;
      if (oldest !== undefined) stringSnapshotCache.delete(oldest);
    }
    stringSnapshotCache.set(key, snap);
    return;
  }
  objectSnapshotCache.set(key, snap);
}

/** Clears the in-isolate rules/shares snapshot (called automatically by every write in this module). */
export function invalidateAccessPolicyCache(): void {
  snapshotGeneration++;
  objectSnapshotCache = new WeakMap<object, PolicySnapshot>();
  stringSnapshotCache.clear();
}

export interface AccessPolicyOptions {
  store: AccessPolicyStore;
  /** String or the AGENT_HUB binding object (stable per isolate). */
  cacheKey?: string | object;
  now?: number;
}

export async function loadAccessPolicySnapshot(opts: AccessPolicyOptions): Promise<PolicySnapshot> {
  const key = opts.cacheKey ?? 'default';
  const now = opts.now ?? Date.now();
  const hit = getCachedSnapshot(key);
  if (hit && hit.expiresAt > now) return hit;
  const gen = snapshotGeneration;
  const [rules, shares] = await Promise.all([opts.store.listAccessPolicyRules(), opts.store.listMcpServerShares()]);
  const snap: PolicySnapshot = {
    expiresAt: now + ACCESS_POLICY_CACHE_TTL_MS,
    rules: rules.map((r) => ({ subject: r.subject, resource: r.resource, effect: r.effect })),
    shares: shares.map((s) => ({ ownerUserId: s.ownerUserId, slug: s.slug, subject: s.subject })),
  };
  if (gen === snapshotGeneration) setCachedSnapshot(key, snap);
  return snap;
}

/** May the caller send a request to this path? Go knows which paths the rules are about, and how to spell them. */
export async function evaluateRouteAccess(
  caller: AccessCallerContext,
  path: string,
  opts: AccessPolicyOptions,
): Promise<RouteDecision> {
  const { rules } = caller.role === 'owner' ? { rules: [] } : await loadAccessPolicySnapshot(opts);
  return callCoreWasm<RouteDecision>('access_policy_route', { rules, caller, path });
}

// ---------------------------------------------------------------------------------------------------------------
// CRUD
// ---------------------------------------------------------------------------------------------------------------

type Checked<T> = ({ ok: true } & T) | AccessPolicyFailure;

function checkRule(rule: { subject: string; resource: string; effect: string }, meta?: { actorUserId: string; now: number }) {
  return callCoreWasm<Checked<{ rule: AccessPolicyRuleRow }>>('access_policy_normalize_rule', {
    rule,
    ...(meta ? { actorUserId: meta.actorUserId, now: meta.now } : {}),
  });
}

function checkShare(
  share: { ownerUserId: string; slug: string; subject: string },
  extra?: { now?: number; checkServer?: boolean; server?: { userId: string; slug: string } | null },
) {
  return callCoreWasm<Checked<{ share: McpServerShareRow }>>('access_policy_normalize_share', {
    share,
    ...(extra?.now !== undefined ? { now: extra.now } : {}),
    ...(extra?.checkServer ? { checkServer: true, server: extra.server ?? null } : {}),
  });
}

export async function putAccessPolicyRule(params: {
  store: AccessPolicyStore;
  subject: string;
  resource: string;
  effect: string;
  actorUserId: string;
  now?: number;
}): Promise<{ ok: true; rule: AccessPolicyRuleRow } | AccessPolicyFailure> {
  const { subject, resource, effect } = params;
  const norm = checkRule({ subject, resource, effect }, { actorUserId: params.actorUserId ?? '', now: params.now ?? Date.now() });
  if (!norm.ok) return norm;
  await params.store.putAccessPolicyRule(norm.rule);
  invalidateAccessPolicyCache();
  return { ok: true, rule: norm.rule };
}

export async function deleteAccessPolicyRule(params: {
  store: AccessPolicyStore;
  subject: string;
  resource: string;
}): Promise<{ ok: true; deleted: boolean; subject: string; resource: string } | AccessPolicyFailure> {
  // Canonicalize with a dummy effect so "route:/v1/x/" deletes the stored "route:/v1/x".
  const { subject, resource } = params;
  const norm = checkRule({ subject, resource, effect: 'allow' });
  if (!norm.ok) return norm;
  const deleted = await params.store.deleteAccessPolicyRule(norm.rule.subject, norm.rule.resource);
  invalidateAccessPolicyCache();
  return { ok: true, deleted: Boolean(deleted), subject: norm.rule.subject, resource: norm.rule.resource };
}

/**
 * Shares ownerUserId's server `slug` with `subject` ("*" or a userId). When `vaultStore` is given the server must
 * exist in the owner's vault. Who may call this (the server owner, or a hub owner) is the route's decision.
 */
export async function putMcpServerShare(params: {
  store: AccessPolicyStore;
  vaultStore?: McpVaultStore;
  ownerUserId: string;
  slug: string;
  subject: string;
  now?: number;
}): Promise<{ ok: true; share: McpServerShareRow } | AccessPolicyFailure> {
  const { ownerUserId, slug, subject } = params;
  const now = params.now ?? Date.now();
  const norm = checkShare({ ownerUserId, slug, subject }, { now });
  if (!norm.ok) return norm;
  if (params.vaultStore) {
    const row = await params.vaultStore.getServer(norm.share.ownerUserId, norm.share.slug);
    const verified = checkShare(norm.share, {
      now,
      checkServer: true,
      server: row ? { userId: row.userId, slug: row.slug } : null,
    });
    if (!verified.ok) return verified;
  }
  await params.store.putMcpServerShare(norm.share);
  invalidateAccessPolicyCache();
  return { ok: true, share: norm.share };
}

export async function deleteMcpServerShare(params: {
  store: AccessPolicyStore;
  ownerUserId: string;
  slug: string;
  subject: string;
}): Promise<{ ok: true; deleted: boolean } | AccessPolicyFailure> {
  const { ownerUserId, slug, subject } = params;
  const norm = checkShare({ ownerUserId, slug, subject });
  if (!norm.ok) return norm;
  const deleted = await params.store.deleteMcpServerShare(norm.share.ownerUserId, norm.share.slug, norm.share.subject);
  invalidateAccessPolicyCache();
  return { ok: true, deleted: Boolean(deleted) };
}

/** Removes shares for one server (`slug` given) or all shares owned by / granted to a user, and invalidates the cache. */
export async function purgeMcpServerShares(
  store: AccessPolicyStore,
  match: { ownerUserId?: string; slug?: string; userId?: string },
): Promise<number> {
  const owner = match.ownerUserId !== undefined ? (match.ownerUserId.trim() || 'owner') : undefined;
  const slug = match.slug !== undefined ? match.slug.trim().toLowerCase() : undefined;
  const uid = match.userId !== undefined ? match.userId.trim() : undefined;
  const shares = (await store.listMcpServerShares()).filter((s) => {
    if (uid && (s.ownerUserId === uid || s.subject === uid)) return true;
    if (owner !== undefined && slug !== undefined && s.ownerUserId === owner && s.slug === slug) return true;
    return false;
  });
  for (const s of shares) {
    await store.deleteMcpServerShare(s.ownerUserId, s.slug, s.subject);
  }
  if (shares.length > 0) invalidateAccessPolicyCache();
  return shares.length;
}

/** Removes all per-user `access_policies` rules targeting `userId` and invalidates the isolate snapshot cache. */
export async function purgeUserAccessPolicyRules(store: AccessPolicyStore, userId: string): Promise<number> {
  const uid = userId.trim();
  if (!uid || uid === '*') return 0;
  const rules = (await store.listAccessPolicyRules()).filter((r) => r.subject === uid);
  for (const r of rules) {
    await store.deleteAccessPolicyRule(r.subject, r.resource);
  }
  if (rules.length > 0) invalidateAccessPolicyCache();
  return rules.length;
}

// ---------------------------------------------------------------------------------------------------------------
// Shared-server resolution for federation (credentials stay in the owner's vault)
// ---------------------------------------------------------------------------------------------------------------

/** What a member sees about a server shared with them: never URLs, auth summaries, or credentials. */
export interface SharedMcpServerSummary {
  ref: string;
  ownerUserId: string;
  slug: string;
  name: string;
  enabled: boolean;
  toolCount: number;
  tools: CachedMcpToolSchema[];
}

async function listAllowedShareRefs(
  userId: string,
  opts: AccessPolicyOptions,
): Promise<Array<{ ownerUserId: string; slug: string; ref: string }>> {
  const snap = await loadAccessPolicySnapshot(opts);
  if (snap.shares.length === 0) return [];
  return callCoreWasm<{ servers: Array<{ ownerUserId: string; slug: string; ref: string }> }>('access_policy_list_shared', {
    rules: snap.rules,
    shares: snap.shares,
    callerUserId: userId,
  }).servers;
}

/** Servers other users shared with `userId` (that policy still allows and that still exist in the owner's vault). */
export async function listSharedServersFor(
  userId: string,
  opts: AccessPolicyOptions & { vaultStore: McpVaultStore },
): Promise<SharedMcpServerSummary[]> {
  const refs = await listAllowedShareRefs(userId, opts);
  if (refs.length === 0) return [];
  const candidates = await Promise.all(
    refs.map(async (ref) => {
      const row = await opts.vaultStore.getServer(ref.ownerUserId, ref.slug);
      return {
        ref,
        hasRow: Boolean(row),
        userId: row?.userId ?? '',
        slug: row?.slug ?? '',
        name: row?.name ?? '',
        enabled: row?.enabled ?? false,
        cachedTools: row?.cachedTools ?? [],
      };
    }),
  );
  return callCoreWasm<{ summaries: SharedMcpServerSummary[] }>('access_policy_list_shared', { candidates }).summaries;
}

/**
 * Own + shared rows usable by `userId`, for `tryScrapeViaConnectedMcp`. Shared rows whose slug collides with one of
 * the caller's own slugs (or with an earlier shared row) are dropped so a slug-keyed plan stays unambiguous; `refBySlug`
 * maps each returned slug to the ref `executeFederatedMcpQuery` must be called with.
 */
export async function listCallableServersForCaller(
  userId: string,
  opts: AccessPolicyOptions & { vaultStore: McpVaultStore },
): Promise<{ rows: StoredMcpServerRow[]; refBySlug: Map<string, string> }> {
  const own = await opts.vaultStore.listServers(userId);
  const shareRefs = await listAllowedShareRefs(userId, opts);
  const sharedRows = await Promise.all(shareRefs.map((ref) => opts.vaultStore.getServer(ref.ownerUserId, ref.slug)));
  const selected = callCoreWasm<{
    ownIndices: number[];
    sharedIndices: number[];
    refEntries: Array<[string, string]>;
  }>('access_policy_callable', {
    own: own.map((r, index) => ({ index, id: r.id, userId: r.userId, slug: r.slug })),
    shared: shareRefs.map((ref, index) => {
      const row = sharedRows[index];
      return { index, ref, hasRow: Boolean(row), userId: row?.userId ?? '', slug: row?.slug ?? '' };
    }),
  });
  const rows: StoredMcpServerRow[] = [
    ...selected.ownIndices.map((i) => own[i]!),
    ...selected.sharedIndices.map((i) => sharedRows[i]!),
  ];
  return { rows, refBySlug: new Map(selected.refEntries) };
}

/**
 * Resolves a caller-supplied server ref. The caller's own server (by id or slug) always wins; otherwise a share is
 * consulted ("<ownerUserId>/<slug>" or an unambiguous "<slug>"). The returned row is the OWNER's row, so vault
 * unsealing stays bound to `row.userId` and credentials never move between users. Unshared/denied refs return the
 * same 404 as missing ones.
 */
export async function resolveMcpServerForCaller(
  params: AccessPolicyOptions & { vaultStore: McpVaultStore; callerUserId: string; ref: string },
): Promise<{ ok: true; ownerUserId: string; server: StoredMcpServerRow; shared: boolean } | AccessPolicyFailure> {
  const rawRef = String(params.ref ?? '');
  const cleanRef = rawRef.trim();
  const own = cleanRef ? await params.vaultStore.getServer(params.callerUserId, cleanRef) : null;
  const ownMatches = Boolean(
    own && (own.id.toLowerCase() === cleanRef.toLowerCase() || own.slug.toLowerCase() === cleanRef.toLowerCase()),
  );
  const snap = ownMatches ? { rules: [], shares: [] } : await loadAccessPolicySnapshot(params);
  const res = callCoreWasm<
    ({ ok: true; shared: boolean; ownerUserId: string; slug: string; ref: string } | AccessPolicyFailure)
  >('access_policy_resolve_shared', {
    rules: snap.rules,
    shares: snap.shares,
    callerUserId: params.callerUserId,
    ref: rawRef,
    checkCaller: true,
    own: own ? { index: 0, id: own.id, userId: own.userId, slug: own.slug } : null,
  });
  if (!res.ok) return res;
  if (!res.shared) return { ok: true, ownerUserId: res.ownerUserId, server: own!, shared: false };
  const row = await params.vaultStore.getServer(res.ownerUserId, res.slug);
  const verified = callCoreWasm<{ ok: true } | AccessPolicyFailure>('access_policy_resolve_shared', {
    verifyRow: {
      ownerUserId: res.ownerUserId,
      slug: res.slug,
      hasRow: Boolean(row),
      rowUserId: row?.userId ?? '',
      rowSlug: row?.slug ?? '',
    },
  });
  if (!verified.ok) return verified;
  return { ok: true, ownerUserId: res.ownerUserId, server: row!, shared: true };
}

// ---------------------------------------------------------------------------------------------------------------
// Audit
// ---------------------------------------------------------------------------------------------------------------

/** The activity-log event for a change of a policy rule or a share. */
export function accessPolicyEvent(change: {
  action: 'rule_set' | 'rule_delete' | 'share_set' | 'share_delete';
  actorUserId: string;
  subject: string;
  resource?: string;
  effect?: string;
  ownerUserId?: string;
  slug?: string;
}): HubEventInput {
  return callCoreWasm<HubEventInput>('access_policy_event', change);
}
