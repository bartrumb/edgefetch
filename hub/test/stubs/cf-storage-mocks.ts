/**
 * Pure Node 22.5+ (`node:sqlite`, `node:fs`, `node:path`, `node:crypto`) Cloudflare Worker storage & Durable Object
 * test doubles (`D1Database`, `R2Bucket`, and `DurableObjectNamespace<AgentHubDO>`) for `hub/test/*`.
 * Zero third-party WebSocket or Node HTTP server dependencies.
 */
import { createHash } from 'node:crypto';
import { mkdirSync, readFileSync } from 'node:fs';
import { mkdir, readFile, rm, stat, writeFile } from 'node:fs/promises';
import { dirname, resolve } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import type { AccessPolicyStore } from '../../src/access-policy';
import type { ActivityStore } from '../../src/activity-log';
import type { AgentHubEngine, HubSocketLike } from '../../src/agent-hub';
import { AgentHubDO } from '../../src/agent-hub-do';
import { type ApiKeyRows, type ApiKeyVaultStore, withSealing } from '../../src/api-key-store';
import type { HubSettingsStore } from '../../src/dev-telemetry';
import type { Env } from '../../src/env';
import type { McpVaultStore } from '../../src/mcp-vault';
import type { OAuthStore } from '../../src/oauth/types';
import { sqlBindings, sqlStorage } from '../support/stores';

class LocalWebSocketRequestResponsePair {
  constructor(readonly request: string, readonly response: string) {}
}
Object.defineProperty(globalThis, 'WebSocketRequestResponsePair', { value: LocalWebSocketRequestResponsePair, configurable: true });

if (typeof (globalThis.crypto as unknown as { DigestStream?: unknown }).DigestStream !== 'function') {
  class NodeDigestStream extends WritableStream<Uint8Array> {
    public readonly digest: Promise<ArrayBuffer>;
    constructor(algorithm: string) {
      const hasher = createHash(algorithm.toLowerCase().replace('-', ''));
      let resolveDigest!: (buf: ArrayBuffer) => void;
      const digestPromise = new Promise<ArrayBuffer>((res) => {
        resolveDigest = res;
      });
      super({
        write: (chunk) => {
          hasher.update(chunk);
        },
        close: () => {
          const out = hasher.digest();
          resolveDigest(out.buffer.slice(out.byteOffset, out.byteOffset + out.byteLength));
        },
      });
      this.digest = digestPromise;
    }
  }
  Object.defineProperty(globalThis.crypto, 'DigestStream', { value: NodeDigestStream, configurable: true });
}

class LocalD1Statement {
  private readonly db: DatabaseSync;
  private readonly sql: string;
  private readonly params: unknown[];

  constructor(db: DatabaseSync, sql: string, params: unknown[] = []) {
    this.db = db;
    this.sql = sql;
    this.params = params;
  }

  bind(...values: unknown[]): LocalD1Statement {
    return new LocalD1Statement(this.db, this.sql, values);
  }

  async all<T = Record<string, unknown>>(): Promise<{ results: T[]; success: true; meta: Record<string, unknown> }> {
    const stmt = this.db.prepare(this.sql);
    const bound = sqlBindings(this.params);
    const trimmed = this.sql.trimStart().toUpperCase();
    if (trimmed.startsWith('SELECT') || trimmed.startsWith('WITH') || trimmed.startsWith('PRAGMA') || /\bRETURNING\b/i.test(this.sql)) {
      return { results: stmt.all(...bound) as T[], success: true, meta: { changes: 0 } };
    }
    const res = stmt.run(...bound);
    return { results: [], success: true, meta: { changes: Number(res.changes), last_row_id: Number(res.lastInsertRowid) } };
  }

  async first<T = Record<string, unknown>>(colName?: string): Promise<T | null> {
    const row = this.db.prepare(this.sql).get(...sqlBindings(this.params)) as Record<string, unknown> | undefined;
    if (!row) return null;
    return colName !== undefined ? ((row[colName] as T) ?? null) : (row as T);
  }

  async run(): Promise<{ success: true; meta: { changes: number; last_row_id: number } }> {
    const res = this.db.prepare(this.sql).run(...sqlBindings(this.params));
    return { success: true, meta: { changes: Number(res.changes), last_row_id: Number(res.lastInsertRowid) } };
  }

  async raw<T = unknown[]>(): Promise<T[]> {
    const out = await this.all<Record<string, unknown>>();
    return out.results.map((r) => Object.values(r) as unknown as T);
  }
}

export class NodeSqliteD1Database {
  public readonly db: DatabaseSync;

  constructor(filePath: string, migrations: Array<{ name: string; sql?: string; path?: string }> | string[] = []) {
    if (filePath !== ':memory:') mkdirSync(dirname(resolve(filePath)), { recursive: true });
    this.db = new DatabaseSync(filePath);
    this.db.exec('PRAGMA journal_mode = WAL; PRAGMA synchronous = NORMAL; CREATE TABLE IF NOT EXISTS _ef_migrations (name TEXT PRIMARY KEY);');
    for (const item of migrations) {
      const migKey = typeof item === 'string' ? item.replace(/\\/g, '/').split('/').slice(-2).join('/') : item.name;
      if (this.db.prepare('SELECT 1 FROM _ef_migrations WHERE name = ?').get(migKey)) continue;
      const sql = typeof item === 'string' ? readFileSync(item, 'utf8') : item.sql ?? readFileSync(item.path!, 'utf8');
      this.db.exec(sql);
      this.db.prepare('INSERT INTO _ef_migrations (name) VALUES (?)').run(migKey);
    }
  }

  prepare(query: string): LocalD1Statement {
    return new LocalD1Statement(this.db, query);
  }

  async batch<T = unknown>(statements: LocalD1Statement[]): Promise<Array<{ results: T[]; success: true; meta: Record<string, unknown> }>> {
    const out: Array<{ results: T[]; success: true; meta: Record<string, unknown> }> = [];
    this.db.exec('BEGIN IMMEDIATE');
    try {
      for (const st of statements) out.push(await st.all<T>());
      this.db.exec('COMMIT');
      return out;
    } catch (err) {
      this.db.exec('ROLLBACK');
      throw err;
    }
  }

  async exec(query: string): Promise<{ count: number; duration: number }> {
    const t0 = Date.now();
    this.db.exec(query);
    return { count: 1, duration: Date.now() - t0 };
  }

  close(): void {
    try {
      this.db.close();
    } catch {
      // ignore
    }
  }
}

function safeRelPath(rootDir: string, key: string): string {
  const clean = key.replace(/^\/+/, '').replace(/\.\.(\/|\\|$)/g, '_');
  const full = resolve(rootDir, clean);
  if (!full.startsWith(resolve(rootDir))) throw new Error('invalid artifact key');
  return full;
}

export class NodeFsR2Bucket {
  private readonly rootDir: string;

  constructor(rootDir: string) {
    this.rootDir = rootDir;
    mkdirSync(resolve(rootDir), { recursive: true });
  }

  async head(key: string): Promise<{ key: string; size: number; uploaded: Date; etag: string } | null> {
    try {
      const st = await stat(safeRelPath(this.rootDir, key));
      return { key, size: st.size, uploaded: st.mtime, etag: `"${st.size}-${st.mtimeMs}"` };
    } catch {
      return null;
    }
  }

  async get(key: string): Promise<{
    key: string;
    size: number;
    uploaded: Date;
    body: ReadableStream<Uint8Array>;
    arrayBuffer(): Promise<ArrayBuffer>;
    text(): Promise<string>;
    json<T = unknown>(): Promise<T>;
    blob(): Promise<Blob>;
  } | null> {
    const file = safeRelPath(this.rootDir, key);
    try {
      const [buf, st] = await Promise.all([readFile(file), stat(file)]);
      const bytes = new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength);
      return {
        key,
        size: bytes.byteLength,
        uploaded: st.mtime,
        body: new Blob([bytes]).stream() as ReadableStream<Uint8Array>,
        arrayBuffer: async () => bytes.slice().buffer,
        text: async () => new TextDecoder().decode(bytes),
        json: async <T = unknown>() => JSON.parse(new TextDecoder().decode(bytes)) as T,
        blob: async () => new Blob([bytes]),
      };
    } catch {
      return null;
    }
  }

  async put(
    key: string,
    value: ReadableStream<Uint8Array> | ArrayBuffer | ArrayBufferView | string | Blob | null,
    options?: {
      sha256?: string;
      onlyIf?: Headers | { etagDoesNotMatch?: string };
      httpMetadata?: Record<string, string>;
      customMetadata?: Record<string, string>;
    },
  ): Promise<{ key: string; size: number; uploaded: Date } | null> {
    const file = safeRelPath(this.rootDir, key);
    const wantsIfNoneMatch =
      options?.onlyIf instanceof Headers ? options.onlyIf.get('if-none-match') === '*' : options?.onlyIf?.etagDoesNotMatch === '*';
    if (wantsIfNoneMatch && (await this.head(key))) return null;

    let bytes: Uint8Array;
    if (value === null) bytes = new Uint8Array(0);
    else if (typeof value === 'string') bytes = new TextEncoder().encode(value);
    else if (value instanceof ArrayBuffer) bytes = new Uint8Array(value);
    else if (ArrayBuffer.isView(value)) bytes = new Uint8Array(value.buffer, value.byteOffset, value.byteLength);
    else if (value instanceof Blob) bytes = new Uint8Array(await value.arrayBuffer());
    else bytes = new Uint8Array(await new Response(value).arrayBuffer());

    if (options?.sha256) {
      const gotSha = createHash('sha256').update(bytes).digest('hex');
      if (gotSha.toLowerCase() !== options.sha256.toLowerCase()) throw new Error('R2 sha256 checksum mismatch');
    }

    await mkdir(dirname(file), { recursive: true });
    await writeFile(file, bytes);
    return { key, size: bytes.byteLength, uploaded: new Date() };
  }

  async delete(keys: string | string[]): Promise<void> {
    for (const k of Array.isArray(keys) ? keys : [keys]) {
      await rm(safeRelPath(this.rootDir, k), { force: true }).catch(() => undefined);
    }
  }
}

/** The hub's end of a node's WebSocket. */
class InMemoryAgentSocket implements HubSocketLike {
  private attachment: unknown = null;
  private closed = false;
  readonly sentMessages: string[] = [];

  constructor(
    private readonly onText: (sock: InMemoryAgentSocket, text: string) => void,
    private readonly onClosed: (sock: InMemoryAgentSocket, code: number, reason: string) => void,
    private readonly onServerMessage?: (msg: string) => void,
  ) {}

  get readyState(): number {
    return this.closed ? 3 : 1;
  }

  send(data: string): void {
    if (this.closed) throw new Error('websocket_closed');
    this.sentMessages.push(data);
    this.onServerMessage?.(data);
  }

  receiveFromClient(text: string): void {
    if (this.closed) return;
    if (text === 'ping') this.send('pong');
    else this.onText(this, text);
  }

  close(code = 1000, reason = ''): void {
    if (this.closed) return;
    this.closed = true;
    this.onClosed(this, code, reason.slice(0, 100));
  }

  serializeAttachment(value: unknown): void {
    this.attachment = structuredClone(value);
  }

  deserializeAttachment(): unknown {
    return this.attachment ? structuredClone(this.attachment) : null;
  }
}

/** What `AgentHubDO` needs of the Workers runtime: its SQLite database, its sockets and its alarm. */
class LocalDurableObjectState {
  readonly db: DatabaseSync;
  private readonly sockets = new Map<InMemoryAgentSocket, string[]>();
  private alarmAt: number | null = null;
  readonly storage;

  constructor(database: string | DatabaseSync) {
    if (typeof database === 'string' && database !== ':memory:') mkdirSync(dirname(resolve(database)), { recursive: true });
    this.db = typeof database === 'string' ? new DatabaseSync(database) : database;
    this.db.exec('PRAGMA journal_mode = WAL');
    this.storage = {
      sql: sqlStorage(this.db),
      getAlarm: async () => this.alarmAt,
      setAlarm: async (at: number) => {
        this.alarmAt = at;
      },
    };
  }

  setWebSocketAutoResponse(): void {}

  async blockConcurrencyWhile<T>(fn: () => Promise<T>): Promise<T> {
    return await fn();
  }

  acceptWebSocket(socket: InMemoryAgentSocket, tags: string[]): void {
    this.sockets.set(socket, tags);
  }

  getWebSockets(tag?: string): InMemoryAgentSocket[] {
    return [...this.sockets].filter(([, tags]) => !tag || tags.includes(tag)).map(([socket]) => socket);
  }

  forget(socket: InMemoryAgentSocket): void {
    this.sockets.delete(socket);
  }
}

type HubInternals = {
  engine: AgentHubEngine;
  oauth: OAuthStore;
  mcpVault: McpVaultStore;
  apiKeyVault: ApiKeyRows;
  activity: ActivityStore;
  settings: HubSettingsStore;
  accessPolicy: AccessPolicyStore;
  admitNode(socket: unknown, siteId: string, arch: string | null, about: Record<string, string | null>): Promise<void>;
};

// biome-ignore lint/suspicious/noExplicitAny: each test names the arguments it reads
type HubMethods = Record<string, (...args: any[]) => Promise<any>>;

/** What a hub with no node connected answers; the suite's own Go node then does the job. */
export const noNodeConnected = { ok: false, status: 503, error: 'no_agents' } as const;

/** The hub's real `AgentHubDO`, run in this process instead of by Cloudflare. */
export class LocalAgentHubCoordinator {
  private readonly state: LocalDurableObjectState;
  readonly hub: AgentHubDO;
  private readonly inside: HubInternals;

  constructor(database: string | DatabaseSync, env: Partial<Env> = {}) {
    this.state = new LocalDurableObjectState(database);
    this.hub = new AgentHubDO(this.state as unknown as DurableObjectState, env as Env);
    this.inside = this.hub as unknown as HubInternals;
  }

  get engine(): AgentHubEngine {
    return this.inside.engine;
  }
  get oauth(): OAuthStore {
    return this.inside.oauth;
  }
  get mcpVault(): McpVaultStore {
    return this.inside.mcpVault;
  }
  get apiKeyVault(): ApiKeyVaultStore {
    return withSealing(this.inside.apiKeyVault);
  }
  get activity(): ActivityStore {
    return this.inside.activity;
  }
  get settings(): HubSettingsStore {
    return this.inside.settings;
  }
  get accessPolicy(): AccessPolicyStore {
    return this.inside.accessPolicy;
  }

  /** Connects a node whose end of the socket the test plays. */
  connectNode(params: {
    siteId: string;
    arch?: string | null;
    version?: string | null;
    browserVersion?: string | null;
    browserSandbox?: string | null;
    capabilities?: string | null;
    publicIp?: string | null;
    onServerMessage?: (msg: string) => void;
  }): { socket: HubSocketLike; sentMessages: string[]; sendFromAgent: (text: string) => void; close: (code?: number, reason?: string) => void } {
    const socket = new InMemoryAgentSocket(
      (sock, text) => void this.hub.webSocketMessage(sock as unknown as WebSocket, text),
      (sock, code, reason) => {
        this.state.forget(sock);
        void this.hub.webSocketClose(sock as unknown as WebSocket, code, reason);
      },
      params.onServerMessage,
    );
    void this.inside.admitNode(socket, params.siteId, params.arch ?? null, {
      version: params.version ?? null,
      browserVersion: params.browserVersion ?? null,
      browserSandbox: params.browserSandbox ?? null,
      publicIp: params.publicIp ?? null,
      capabilities: params.capabilities ?? null,
    });
    return { socket, sentMessages: socket.sentMessages, sendFromAgent: (t) => socket.receiveFromClient(t), close: (c, r) => socket.close(c, r) };
  }

  syncTrackerList(version: string | null, frames: string[]): void {
    void this.hub.syncTrackerList(version, frames);
  }

  /**
   * The stub a Worker gets: as over RPC, each method of the object answers with a promise and gets copies of its
   * arguments. `steered` replaces the few methods a test has to control, such as one that fails.
   */
  stub(steered: HubMethods = {}): HubMethods {
    const methods = Object.getOwnPropertyNames(AgentHubDO.prototype).filter((name) => name !== 'constructor');
    const hub = this.hub as unknown as Record<string, (...args: unknown[]) => unknown>;
    const real = Object.fromEntries(
      methods.map((name) => [name, name === 'fetch'
        ? async (request: unknown) => await hub.fetch!(request)
        : async (...args: unknown[]) => structuredClone(await hub[name]!(...structuredClone(args)))]),
    );
    return { ...real, ...steered };
  }

  asNamespace(steered?: HubMethods): { idFromName: (name: string) => string; get: (_id?: unknown) => HubMethods } {
    const stub = this.stub(steered);
    return { idFromName: (name) => name, get: () => stub };
  }

  close(): void {
    for (const socket of this.state.getWebSockets()) socket.close(1001, 'shutdown');
    if (this.state.db.isOpen) this.state.db.close();
  }
}

export function createLocalFetchBinding<Env>(
  worker: { fetch(request: Request, env: Env, ctx?: ExecutionContext): Promise<Response> | Response },
  env: Env,
  ctx?: ExecutionContext,
): { fetch: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response> } {
  return {
    fetch: async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request && !init ? input : new Request(input, init);
      return await worker.fetch(req, env, ctx);
    },
  };
}
