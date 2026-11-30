/**
 * Named caller keys: one API key per caller (an app, script or teammate), managed from the admin Access tab.
 *
 * - Format `ef_<prefix>_<secret>`: `prefix` is 12 public alphanumerics used to find the row, `secret` is 32 random
 *   bytes (base64url). Only SHA-256(key) is stored; the presented key's hash is compared in constant time.
 * - Scopes: `fetch` (POST /fetch, /fetch/batch, /v1/*, /compat/*), `mcp` (/mcp), `admin-read` (GET /agents).
 *   A key used outside its scopes gets 403, never the owner's full access.
 * - Usage: last used time and route, plus a use count kept in memory and flushed with the throttled last-used write.
 * - Events: an append-only log (created, renamed, revoked, first_use).
 * - Legacy `CALLER_TOKEN` / `CALLER_TOKEN_PREVIOUS` / `MCP_TOKEN` use is tracked the same way so the owner can see
 *   which shared tokens are still in use before retiring them.
 *
 * Nothing here ever logs or returns a full key; only the public prefix leaves this module.
 */
import { sameBytes } from './auth';
import type { SqlStorageLike } from './oauth';

export const CALLER_KEY_SCOPES = ['fetch', 'mcp', 'admin-read'] as const;
export type CallerKeyScope = (typeof CALLER_KEY_SCOPES)[number];
export const DEFAULT_CALLER_KEY_SCOPES: readonly CallerKeyScope[] = ['fetch'];

/** Writes of a key's last-used time (and its buffered use count) are throttled to one per this interval. */
export const CALLER_KEY_LAST_USED_WRITE_MS = 60_000;
export const CALLER_KEY_NAME_MAX = 64;
export const MAX_CALLER_KEYS = 200;
export const CALLER_KEY_PREFIX_LEN = 12;
const CALLER_KEY_ROUTE_MAX = 120;
const CALLER_KEY_EVENTS_MAX_READ = 500;

/** A named caller key as stored: the key itself is never stored, only its SHA-256 (base64url). */
export interface CallerKeyRow {
  id: string;
  name: string;
  prefix: string;
  keyHash: string;
  scopes: CallerKeyScope[];
  createdAt: number;
  createdBy: string;
}

/** A named caller key as shown in /admin (never includes the key or its hash). */
export interface CallerKeySummary {
  id: string;
  name: string;
  prefix: string;
  scopes: CallerKeyScope[];
  createdAt: number;
  createdBy: string;
  lastUsedAt: number | null;
  lastUsedRoute: string | null;
  useCount: number;
  revokedAt: number | null;
  revokedBy: string | null;
}

export type CallerKeyEventKind = 'created' | 'renamed' | 'revoked' | 'first_use';

export interface CallerKeyEvent {
  id: number;
  keyId: string;
  prefix: string;
  event: CallerKeyEventKind;
  at: number;
  actor: string | null;
  detail: string | null;
}

export type CallerKeyResolution =
  | { status: 'ok'; key: CallerKeySummary }
  | { status: 'scope_denied'; key: CallerKeySummary }
  | { status: 'invalid' };

export interface ResolveCallerKeyParams {
  prefix: string;
  keyHash: string;
  scope: CallerKeyScope;
  route: string;
  now: number;
  /** False when this request was already counted (a route can authorize the same request more than once). */
  countUse: boolean;
}

export type LegacyCallerTokenKind = 'caller_token' | 'caller_token_previous' | 'mcp_token';
export const LEGACY_CALLER_TOKEN_KINDS: readonly LegacyCallerTokenKind[] = ['caller_token', 'caller_token_previous', 'mcp_token'];

export interface LegacyCallerTokenUsage {
  kind: LegacyCallerTokenKind;
  lastUsedAt: number | null;
  lastUsedRoute: string | null;
  useCount: number;
}

export interface LegacyCallerTokenUseBatch {
  kind: LegacyCallerTokenKind;
  route: string;
  count: number;
  at: number;
}

/** The caller-key part of the OAuth store (implemented by the SQLite and in-memory stores). */
export interface CallerKeyStoreMethods {
  createCallerKey(key: CallerKeyRow): Promise<void> | void;
  listCallerKeys(): Promise<CallerKeySummary[]> | CallerKeySummary[];
  revokeCallerKey(id: string, now: number, actor: string): Promise<boolean> | boolean;
  renameCallerKey(id: string, name: string, now: number, actor: string): Promise<boolean> | boolean;
  /** Finds the live key by prefix, compares its hash in constant time, checks the scope and records the use. */
  resolveCallerKey(params: ResolveCallerKeyParams): Promise<CallerKeyResolution> | CallerKeyResolution;
  listCallerKeyEvents(limit: number): Promise<CallerKeyEvent[]> | CallerKeyEvent[];
  recordLegacyCallerTokenUse(batch: LegacyCallerTokenUseBatch): Promise<void> | void;
  listLegacyCallerTokenUsage(): Promise<LegacyCallerTokenUsage[]> | LegacyCallerTokenUsage[];
}

// ---------------------------------------------------------------------------------------------------------------
// Key format

const ALNUM = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789';

function randomAlnum(len: number): string {
  let out = '';
  const buf = new Uint8Array(len * 2);
  while (out.length < len) {
    crypto.getRandomValues(buf);
    for (const b of buf) {
      // 248 = 4 * 62: rejection sampling keeps every character equally likely.
      if (b < 248 && out.length < len) out += ALNUM[b % 62];
    }
  }
  return out;
}

function base64Url(bytes: Uint8Array): string {
  let bin = '';
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

export async function sha256Base64UrlOf(input: string): Promise<string> {
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(input));
  return base64Url(new Uint8Array(digest));
}

/** Generates a named caller key `ef_<prefix>_<secret>`, shown to the owner once. */
export async function generateCallerKey(): Promise<{ id: string; prefix: string; key: string; keyHash: string }> {
  const prefix = randomAlnum(CALLER_KEY_PREFIX_LEN);
  const secret = new Uint8Array(32);
  crypto.getRandomValues(secret);
  const key = `ef_${prefix}_${base64Url(secret)}`;
  return { id: randomAlnum(10), prefix, key, keyHash: await sha256Base64UrlOf(key) };
}

const CALLER_KEY_RE = new RegExp(`^ef_([A-Za-z0-9]{${CALLER_KEY_PREFIX_LEN}})_([A-Za-z0-9_-]{43,128})$`);

/** Returns the public prefix when `token` has the caller-key shape, else null (no lookup is attempted). */
export function parseCallerKeyPrefix(token: string): string | null {
  const m = CALLER_KEY_RE.exec(token);
  return m ? (m[1] as string) : null;
}

/** Normalizes an owner-supplied key name (no control characters, trimmed, bounded). */
export function normalizeCallerKeyName(raw: unknown): string | null {
  if (typeof raw !== 'string') return null;
  const name = raw.replace(/[\u0000-\u001f\u007f]/g, '').trim().slice(0, CALLER_KEY_NAME_MAX);
  return name.length > 0 ? name : null;
}

/** `undefined` means the default (`fetch` only); an explicit list must be non-empty and contain only known scopes. */
export function normalizeCallerKeyScopes(raw: unknown): CallerKeyScope[] | null {
  if (raw === undefined || raw === null) return [...DEFAULT_CALLER_KEY_SCOPES];
  if (!Array.isArray(raw) || raw.length === 0 || raw.length > CALLER_KEY_SCOPES.length) return null;
  const out: CallerKeyScope[] = [];
  for (const s of raw) {
    if (typeof s !== 'string' || !(CALLER_KEY_SCOPES as readonly string[]).includes(s)) return null;
    if (!out.includes(s as CallerKeyScope)) out.push(s as CallerKeyScope);
  }
  return CALLER_KEY_SCOPES.filter((s) => out.includes(s));
}

function parseStoredScopes(raw: unknown): CallerKeyScope[] {
  const parts = String(raw ?? '').split(',');
  return CALLER_KEY_SCOPES.filter((s) => parts.includes(s));
}

/** Which scope a caller key needs for this path (only consulted for caller keys, never for owner or OAuth tokens). */
export function requiredCallerKeyScope(pathname: string): CallerKeyScope {
  if (pathname === '/mcp' || pathname.startsWith('/mcp/')) return 'mcp';
  if (pathname === '/agents') return 'admin-read';
  return 'fetch';
}

/** `METHOD /path` with no query string (targets and other parameters stay out of the usage record). */
export function callerRouteLabel(request: Request): string {
  let path = '';
  try {
    path = new URL(request.url).pathname;
  } catch {
    path = '';
  }
  return `${request.method.toUpperCase()} ${path}`.slice(0, CALLER_KEY_ROUTE_MAX);
}

// ---------------------------------------------------------------------------------------------------------------
// Per-request dedupe and the isolate-side legacy-token throttle

/** Some routes authorize the same request twice (a pre-check and the handler); each request counts once. */
const countedRequests = new WeakSet<Request>();

export function claimRequestUseCount(request: Request): boolean {
  if (countedRequests.has(request)) return false;
  countedRequests.add(request);
  return true;
}

interface LegacyPending {
  count: number;
  route: string;
  lastFlushAt: number | null;
}
const legacyPending = new Map<LegacyCallerTokenKind, LegacyPending>();

/**
 * Notes one use of a shared legacy token. Counts are buffered in this isolate and written to the hub at most once a
 * minute per token kind, so the hot `/fetch` path does not pay a Durable Object round trip on every request.
 */
export async function noteLegacyCallerTokenUse(params: {
  /** May be absent (some callers authenticate owner tokens without a hub store); tracking is then skipped. */
  store: Partial<Pick<CallerKeyStoreMethods, 'recordLegacyCallerTokenUse'>> | null | undefined;
  request: Request;
  kind: LegacyCallerTokenKind;
  now: number;
}): Promise<void> {
  const store = params.store;
  if (!store || typeof store.recordLegacyCallerTokenUse !== 'function') return;
  if (!claimRequestUseCount(params.request)) return;
  const route = callerRouteLabel(params.request);
  const p = legacyPending.get(params.kind) ?? { count: 0, route, lastFlushAt: null };
  p.count += 1;
  p.route = route;
  legacyPending.set(params.kind, p);
  if (p.lastFlushAt !== null && params.now - p.lastFlushAt < CALLER_KEY_LAST_USED_WRITE_MS) return;
  const count = p.count;
  p.count = 0;
  p.lastFlushAt = params.now;
  try {
    await store.recordLegacyCallerTokenUse({ kind: params.kind, route, count, at: params.now });
  } catch {
    // Usage tracking must never fail a request; keep the count for the next flush.
    p.count += count;
  }
}

/** Test hook: forget buffered legacy-token counts and flush times. */
export function resetLegacyCallerTokenUsageBufferForTests(): void {
  legacyPending.clear();
}

// ---------------------------------------------------------------------------------------------------------------
// Use-count buffer shared by both store backends

interface PendingUse {
  count: number;
  route: string;
}

class CallerKeyUseBuffer {
  private readonly pending = new Map<string, PendingUse>();

  add(id: string, route: string): void {
    const p = this.pending.get(id) ?? { count: 0, route };
    p.count += 1;
    p.route = route;
    this.pending.set(id, p);
  }

  take(id: string): PendingUse | null {
    const p = this.pending.get(id);
    if (!p) return null;
    this.pending.delete(id);
    return p;
  }

  restore(id: string, p: PendingUse): void {
    const cur = this.pending.get(id);
    this.pending.set(id, cur ? { count: cur.count + p.count, route: cur.route } : p);
  }

  /** Overlays not-yet-written uses so the admin list is exact for this hub instance. */
  overlay(k: CallerKeySummary): CallerKeySummary {
    const p = this.pending.get(k.id);
    return p ? { ...k, useCount: k.useCount + p.count, lastUsedRoute: p.route } : k;
  }
}

function isDue(lastUsedAt: number | null, now: number): boolean {
  return lastUsedAt === null || now - lastUsedAt >= CALLER_KEY_LAST_USED_WRITE_MS;
}

// ---------------------------------------------------------------------------------------------------------------
// SQLite backend (Durable Object storage)

interface CallerKeySqlRow {
  id: string;
  name: string;
  prefix: string;
  key_hash: string;
  scopes: string;
  created_at: number;
  created_by: string;
  last_used_at: number | null;
  last_used_route: string | null;
  use_count: number;
  revoked_at: number | null;
  revoked_by: string | null;
}

function summaryFromSql(r: CallerKeySqlRow): CallerKeySummary {
  return {
    id: String(r.id),
    name: String(r.name),
    prefix: String(r.prefix),
    scopes: parseStoredScopes(r.scopes),
    createdAt: Number(r.created_at),
    createdBy: String(r.created_by),
    lastUsedAt: r.last_used_at == null ? null : Number(r.last_used_at),
    lastUsedRoute: r.last_used_route == null ? null : String(r.last_used_route),
    useCount: Number(r.use_count ?? 0),
    revokedAt: r.revoked_at == null ? null : Number(r.revoked_at),
    revokedBy: r.revoked_by == null ? null : String(r.revoked_by),
  };
}

const SUMMARY_COLUMNS =
  'id, name, prefix, key_hash, scopes, created_at, created_by, last_used_at, last_used_route, use_count, revoked_at, revoked_by';

export function createSqliteCallerKeyMethods(sql: SqlStorageLike): CallerKeyStoreMethods {
  let ready = false;
  const buffer = new CallerKeyUseBuffer();
  const ensure = () => {
    if (ready) return;
    // One statement per exec: some SQLite drivers compile only the first statement of a batch.
    sql.exec(`
      CREATE TABLE IF NOT EXISTS caller_keys (
        id TEXT PRIMARY KEY,
        name TEXT NOT NULL,
        prefix TEXT NOT NULL UNIQUE,
        key_hash TEXT NOT NULL,
        scopes TEXT NOT NULL,
        created_at INTEGER NOT NULL,
        created_by TEXT NOT NULL,
        last_used_at INTEGER,
        last_used_route TEXT,
        use_count INTEGER NOT NULL DEFAULT 0,
        revoked_at INTEGER,
        revoked_by TEXT
      );
    `);
    sql.exec(`
      CREATE TABLE IF NOT EXISTS caller_key_events (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        key_id TEXT NOT NULL,
        prefix TEXT NOT NULL,
        event TEXT NOT NULL,
        at INTEGER NOT NULL,
        actor TEXT,
        detail TEXT
      );
    `);
    sql.exec(`
      CREATE TABLE IF NOT EXISTS caller_token_usage (
        kind TEXT PRIMARY KEY,
        last_used_at INTEGER,
        last_used_route TEXT,
        use_count INTEGER NOT NULL DEFAULT 0
      );
    `);
    ready = true;
  };
  // Append-only: this module never UPDATEs or DELETEs caller_key_events rows.
  const appendEvent = (keyId: string, prefix: string, event: CallerKeyEventKind, at: number, actor: string | null, detail: string | null) => {
    sql.exec(
      'INSERT INTO caller_key_events (key_id, prefix, event, at, actor, detail) VALUES (?, ?, ?, ?, ?, ?)',
      keyId,
      prefix,
      event,
      at,
      actor,
      detail,
    );
  };
  const getRow = (id: string): CallerKeySqlRow | undefined =>
    sql.exec<CallerKeySqlRow>(`SELECT ${SUMMARY_COLUMNS} FROM caller_keys WHERE id = ?`, id).toArray()[0];

  return {
    createCallerKey(k) {
      ensure();
      sql.exec(
        'INSERT INTO caller_keys (id, name, prefix, key_hash, scopes, created_at, created_by) VALUES (?, ?, ?, ?, ?, ?, ?)',
        k.id,
        k.name,
        k.prefix,
        k.keyHash,
        k.scopes.join(','),
        k.createdAt,
        k.createdBy,
      );
      appendEvent(k.id, k.prefix, 'created', k.createdAt, k.createdBy, `name=${k.name}; scopes=${k.scopes.join(',')}`);
    },
    listCallerKeys() {
      ensure();
      return sql
        .exec<CallerKeySqlRow>(`SELECT ${SUMMARY_COLUMNS} FROM caller_keys ORDER BY created_at DESC`)
        .toArray()
        .map((r) => buffer.overlay(summaryFromSql(r)));
    },
    revokeCallerKey(id, now, actor) {
      ensure();
      const r = getRow(id);
      if (!r || r.revoked_at != null) return false;
      const p = buffer.take(id);
      sql.exec(
        'UPDATE caller_keys SET revoked_at = ?, revoked_by = ?, use_count = use_count + ? WHERE id = ? AND revoked_at IS NULL',
        now,
        actor,
        p?.count ?? 0,
        id,
      );
      appendEvent(id, String(r.prefix), 'revoked', now, actor, null);
      return true;
    },
    renameCallerKey(id, name, now, actor) {
      ensure();
      const r = getRow(id);
      if (!r) return false;
      if (String(r.name) === name) return true;
      sql.exec('UPDATE caller_keys SET name = ? WHERE id = ?', name, id);
      appendEvent(id, String(r.prefix), 'renamed', now, actor, `${String(r.name)} -> ${name}`);
      return true;
    },
    resolveCallerKey(p) {
      ensure();
      const r = sql
        .exec<CallerKeySqlRow>(`SELECT ${SUMMARY_COLUMNS} FROM caller_keys WHERE prefix = ? AND revoked_at IS NULL`, p.prefix)
        .toArray()[0];
      if (!r || !sameBytes(p.keyHash, String(r.key_hash))) return { status: 'invalid' };
      const summary = summaryFromSql(r);
      if (!summary.scopes.includes(p.scope)) return { status: 'scope_denied', key: buffer.overlay(summary) };
      if (p.countUse) {
        buffer.add(summary.id, p.route);
        if (isDue(summary.lastUsedAt, p.now)) {
          const pend = buffer.take(summary.id);
          if (pend) {
            try {
              sql.exec(
                'UPDATE caller_keys SET last_used_at = ?, last_used_route = ?, use_count = use_count + ? WHERE id = ?',
                p.now,
                pend.route,
                pend.count,
                summary.id,
              );
              if (summary.lastUsedAt === null) appendEvent(summary.id, summary.prefix, 'first_use', p.now, null, pend.route);
              summary.lastUsedAt = p.now;
              summary.lastUsedRoute = pend.route;
              summary.useCount += pend.count;
            } catch {
              buffer.restore(summary.id, pend);
            }
          }
        }
      }
      return { status: 'ok', key: buffer.overlay(summary) };
    },
    listCallerKeyEvents(limit) {
      ensure();
      const n = Math.max(1, Math.min(CALLER_KEY_EVENTS_MAX_READ, Math.floor(limit) || 100));
      return sql
        .exec<{ id: number; key_id: string; prefix: string; event: string; at: number; actor: string | null; detail: string | null }>(
          'SELECT id, key_id, prefix, event, at, actor, detail FROM caller_key_events ORDER BY id DESC LIMIT ?',
          n,
        )
        .toArray()
        .map((e) => ({
          id: Number(e.id),
          keyId: String(e.key_id),
          prefix: String(e.prefix),
          event: String(e.event) as CallerKeyEventKind,
          at: Number(e.at),
          actor: e.actor == null ? null : String(e.actor),
          detail: e.detail == null ? null : String(e.detail),
        }));
    },
    recordLegacyCallerTokenUse(b) {
      ensure();
      sql.exec(
        `INSERT INTO caller_token_usage (kind, last_used_at, last_used_route, use_count) VALUES (?, ?, ?, ?)
         ON CONFLICT(kind) DO UPDATE SET last_used_at = excluded.last_used_at, last_used_route = excluded.last_used_route,
           use_count = caller_token_usage.use_count + excluded.use_count`,
        b.kind,
        b.at,
        b.route,
        b.count,
      );
    },
    listLegacyCallerTokenUsage() {
      ensure();
      const rows = sql
        .exec<{ kind: string; last_used_at: number | null; last_used_route: string | null; use_count: number }>(
          'SELECT kind, last_used_at, last_used_route, use_count FROM caller_token_usage',
        )
        .toArray();
      return LEGACY_CALLER_TOKEN_KINDS.map((kind) => {
        const r = rows.find((x) => x.kind === kind);
        return {
          kind,
          lastUsedAt: r?.last_used_at == null ? null : Number(r.last_used_at),
          lastUsedRoute: r?.last_used_route == null ? null : String(r.last_used_route),
          useCount: Number(r?.use_count ?? 0),
        };
      });
    },
  };
}

// ---------------------------------------------------------------------------------------------------------------
// In-memory backend (tests and the in-process hub)

export function createMemoryCallerKeyMethods(): CallerKeyStoreMethods {
  const keys = new Map<string, CallerKeyRow & Omit<CallerKeySummary, keyof CallerKeyRow>>();
  const events: CallerKeyEvent[] = [];
  const legacy = new Map<LegacyCallerTokenKind, LegacyCallerTokenUsage>();
  const buffer = new CallerKeyUseBuffer();
  const appendEvent = (keyId: string, prefix: string, event: CallerKeyEventKind, at: number, actor: string | null, detail: string | null) => {
    events.push({ id: events.length + 1, keyId, prefix, event, at, actor, detail });
  };
  const summary = (k: CallerKeyRow & Omit<CallerKeySummary, keyof CallerKeyRow>): CallerKeySummary => {
    const { keyHash: _hash, ...rest } = k;
    return buffer.overlay({ ...rest, scopes: [...rest.scopes] });
  };
  return {
    createCallerKey(k) {
      keys.set(k.id, { ...k, scopes: [...k.scopes], lastUsedAt: null, lastUsedRoute: null, useCount: 0, revokedAt: null, revokedBy: null });
      appendEvent(k.id, k.prefix, 'created', k.createdAt, k.createdBy, `name=${k.name}; scopes=${k.scopes.join(',')}`);
    },
    listCallerKeys() {
      return [...keys.values()].sort((a, b) => b.createdAt - a.createdAt).map(summary);
    },
    revokeCallerKey(id, now, actor) {
      const k = keys.get(id);
      if (!k || k.revokedAt !== null) return false;
      k.useCount += buffer.take(id)?.count ?? 0;
      k.revokedAt = now;
      k.revokedBy = actor;
      appendEvent(id, k.prefix, 'revoked', now, actor, null);
      return true;
    },
    renameCallerKey(id, name, now, actor) {
      const k = keys.get(id);
      if (!k) return false;
      if (k.name === name) return true;
      appendEvent(id, k.prefix, 'renamed', now, actor, `${k.name} -> ${name}`);
      k.name = name;
      return true;
    },
    resolveCallerKey(p) {
      let k: (CallerKeyRow & Omit<CallerKeySummary, keyof CallerKeyRow>) | undefined;
      for (const row of keys.values()) {
        if (row.prefix === p.prefix && row.revokedAt === null) k = row;
      }
      if (!k || !sameBytes(p.keyHash, k.keyHash)) return { status: 'invalid' };
      if (!k.scopes.includes(p.scope)) return { status: 'scope_denied', key: summary(k) };
      if (p.countUse) {
        buffer.add(k.id, p.route);
        if (isDue(k.lastUsedAt, p.now)) {
          const pend = buffer.take(k.id);
          if (pend) {
            if (k.lastUsedAt === null) appendEvent(k.id, k.prefix, 'first_use', p.now, null, pend.route);
            k.lastUsedAt = p.now;
            k.lastUsedRoute = pend.route;
            k.useCount += pend.count;
          }
        }
      }
      return { status: 'ok', key: summary(k) };
    },
    listCallerKeyEvents(limit) {
      const n = Math.max(1, Math.min(CALLER_KEY_EVENTS_MAX_READ, Math.floor(limit) || 100));
      return events.slice(-n).reverse().map((e) => ({ ...e }));
    },
    recordLegacyCallerTokenUse(b) {
      const cur = legacy.get(b.kind) ?? { kind: b.kind, lastUsedAt: null, lastUsedRoute: null, useCount: 0 };
      legacy.set(b.kind, { kind: b.kind, lastUsedAt: b.at, lastUsedRoute: b.route, useCount: cur.useCount + b.count });
    },
    listLegacyCallerTokenUsage() {
      return LEGACY_CALLER_TOKEN_KINDS.map(
        (kind) => ({ ...(legacy.get(kind) ?? { kind, lastUsedAt: null, lastUsedRoute: null, useCount: 0 }) }),
      );
    },
  };
}
