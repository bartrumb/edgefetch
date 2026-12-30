/**
 * Admin-managed Hub secret overrides (`hub_secrets` DO SQLite table) — thin WebCrypto + SQLite glue.
 *
 * All name allowlisting (managed vs bootstrap vs unknown), value validation (trim, <= 8 KiB, no control chars,
 * https-only URLs, enum/ident checks), HKDF info + AAD construction (bound to scope user `hub` and the secret NAME),
 * plaintext verification, and status assembly live in Go (`internal/mcpfed/hub_secrets.go`) behind the
 * `hub_secrets_*` WASM ops. This file only runs HKDF/AES-GCM via WebCrypto (`sealWithVaultKeyAead` /
 * `openWithVaultKeyAead` in `mcp-vault.ts`), SHA-256 fingerprints, SQLite rows, and the in-isolate cache.
 *
 * Invariants:
 *  - Values are never returned by any API here except `applyHubSecretOverlay` (which feeds the request env).
 *    Status rows carry `fingerprint` (first 8 hex of SHA-256) for secret names; plain-config names
 *    (provider ids, base URLs, model names, Cloudflare gateway/provider/alias) also carry `value`.
 *  - Bootstrap names (CALLER_TOKEN, VAULT_MASTER_KEY, ...) are status-only; set/delete reject them.
 *  - Without a valid VAULT_MASTER_KEY, set/delete fail with `vault_master_key_unconfigured` and the overlay is a no-op.
 *  - The overlay cache lives for HUB_SECRETS_CACHE_TTL_MS per isolate and is cleared by set/delete in this isolate;
 *    other isolates converge within the TTL.
 */
import { sha256Hex } from './bytes';
import { hubShardNames } from './hub-shards';
import { openWithVaultKeyAead, resetVaultMemosForTests, sealWithVaultKeyAead, validateVaultMasterKey } from './mcp-vault';
import type { SqlStorageLike } from './oauth';
import { callCoreWasm } from './wasm-bridge';

export const HUB_SECRETS_CACHE_TTL_MS = 30_000;

export const HUB_SECRETS_SQLITE_SCHEMA = `
  CREATE TABLE IF NOT EXISTS hub_secrets (
    name TEXT PRIMARY KEY,
    ciphertext TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    updated_by TEXT NOT NULL,
    fingerprint TEXT NOT NULL
  );
`;

export interface HubSecretRow {
  name: string;
  ciphertext: string;
  updatedAt: number;
  updatedBy: string;
  fingerprint: string;
}

/**
 * Storage port. Method names are chosen so an `AgentHubDO` stub exposing the same RPC methods satisfies it directly.
 */
export interface HubSecretsStore {
  listHubSecretRows(): Promise<HubSecretRow[]> | HubSecretRow[];
  putHubSecretRow(row: HubSecretRow): Promise<void> | void;
  deleteHubSecretRow(name: string): Promise<boolean> | boolean;
}

export type HubSecretSource = 'override' | 'env' | 'unset';

export interface HubSecretStatus {
  name: string;
  /** true = settable from /admin; false = bootstrap (status only). */
  managed: boolean;
  /** false for plain-config names whose effective `value` may be shown in full. */
  secret: boolean;
  /** Effective value, ONLY for plain-config names; always null for secrets and bootstrap names. */
  value: string | null;
  source: HubSecretSource;
  fingerprint: string | null;
  envSet: boolean;
  updatedAt: number | null;
  updatedBy: string | null;
  /** Go-owned explanation for the /admin info button (`internal/mcpfed/hub_secret_info.go`). */
  info?: HubSecretInfo;
}

export interface HubSecretInfo {
  name: string;
  what: string;
  benefit: string;
  obtain: string;
  url?: string;
}

export interface HubSecretCatalog {
  managed: string[];
  bootstrap: string[];
  plainConfig: string[];
  info: HubSecretInfo[];
}

export type HubSecretFailure = {
  ok: false;
  status: number;
  error: string;
  message: string;
};

let catalogMemo: HubSecretCatalog | null = null;

/** Go-owned name catalog (`hub_secrets_catalog`). */
export function getHubSecretCatalog(): HubSecretCatalog {
  if (!catalogMemo) {
    catalogMemo = callCoreWasm<HubSecretCatalog>('hub_secrets_catalog', {});
  }
  return catalogMemo;
}

export function createSqliteHubSecretsStore(sql: SqlStorageLike): HubSecretsStore {
  return {
    listHubSecretRows(): HubSecretRow[] {
      return sql
        .exec<{ name: string; ciphertext: string; updated_at: number; updated_by: string; fingerprint: string }>(
          'SELECT name, ciphertext, updated_at, updated_by, fingerprint FROM hub_secrets ORDER BY name ASC',
        )
        .toArray()
        .map((r) => ({
          name: String(r.name),
          ciphertext: String(r.ciphertext),
          updatedAt: Number(r.updated_at),
          updatedBy: String(r.updated_by),
          fingerprint: String(r.fingerprint),
        }));
    },
    putHubSecretRow(row: HubSecretRow): void {
      sql.exec(
        'INSERT OR REPLACE INTO hub_secrets (name, ciphertext, updated_at, updated_by, fingerprint) VALUES (?, ?, ?, ?, ?)',
        row.name,
        row.ciphertext,
        row.updatedAt,
        row.updatedBy,
        row.fingerprint,
      );
    },
    deleteHubSecretRow(name: string): boolean {
      const existed = sql.exec<{ n: number }>('SELECT COUNT(*) AS n FROM hub_secrets WHERE name = ?', name).toArray()[0];
      sql.exec('DELETE FROM hub_secrets WHERE name = ?', name);
      return Number(existed?.n ?? 0) > 0;
    },
  };
}

/** Test hook: forget the memoized key validation so the next call asks the engine again. */
export function resetValidatedKeyMemoForTests(): void {
  resetVaultMemosForTests();
}

interface OverlayCacheEntry {
  expiresAt: number;
  values: Record<string, string>;
  failed: string[];
}

const MAX_STRING_CACHE_ENTRIES = 32;
/** Keyed by a string or by the AGENT_HUB binding object (stable per isolate), so separate hubs never share entries. */
export type HubCacheKey = string | object;
let objectOverlayCache = new WeakMap<object, OverlayCacheEntry>();
const stringOverlayCache = new Map<string, OverlayCacheEntry>();
let objectOverlayInflight = new WeakMap<object, Promise<OverlayCacheEntry>>();
const stringOverlayInflight = new Map<string, Promise<OverlayCacheEntry>>();
let overlayGeneration = 0;

function getOverlayCache(key: HubCacheKey): OverlayCacheEntry | undefined {
  return typeof key === 'string' ? stringOverlayCache.get(key) : objectOverlayCache.get(key);
}

function setOverlayCache(key: HubCacheKey, entry: OverlayCacheEntry): void {
  if (typeof key === 'string') {
    if (stringOverlayCache.has(key)) {
      stringOverlayCache.delete(key);
    } else if (stringOverlayCache.size >= MAX_STRING_CACHE_ENTRIES) {
      const oldest = stringOverlayCache.keys().next().value;
      if (oldest !== undefined) stringOverlayCache.delete(oldest);
    }
    stringOverlayCache.set(key, entry);
    return;
  }
  objectOverlayCache.set(key, entry);
}

function getOverlayInflight(key: HubCacheKey): Promise<OverlayCacheEntry> | undefined {
  return typeof key === 'string' ? stringOverlayInflight.get(key) : objectOverlayInflight.get(key);
}

function setOverlayInflight(key: HubCacheKey, promise: Promise<OverlayCacheEntry>): void {
  if (typeof key === 'string') stringOverlayInflight.set(key, promise);
  else objectOverlayInflight.set(key, promise);
}

function deleteOverlayInflight(key: HubCacheKey, promise: Promise<OverlayCacheEntry>): void {
  if (typeof key === 'string') {
    if (stringOverlayInflight.get(key) === promise) stringOverlayInflight.delete(key);
  } else if (objectOverlayInflight.get(key) === promise) {
    objectOverlayInflight.delete(key);
  }
}

/** Clears every in-isolate overlay cache entry (called automatically by set/delete). */
export function invalidateHubSecretsCache(): void {
  overlayGeneration++;
  objectOverlayCache = new WeakMap<object, OverlayCacheEntry>();
  stringOverlayCache.clear();
  objectOverlayInflight = new WeakMap<object, Promise<OverlayCacheEntry>>();
  stringOverlayInflight.clear();
}

async function decryptRow(cleanKey: string, row: HubSecretRow): Promise<string | null> {
  const prep = callCoreWasm<{
    ok: boolean;
    cleanKey?: string;
    hkdfInfo?: string;
    aad?: string;
    saltB64?: string;
    ivB64?: string;
    ctB64?: string;
  }>('hub_secrets_prepare_unseal', { vaultMasterKey: cleanKey, name: row.name, ciphertext: row.ciphertext });
  if (!prep.ok || !prep.cleanKey || !prep.hkdfInfo || prep.aad === undefined || !prep.saltB64 || !prep.ivB64 || !prep.ctB64) {
    return null;
  }
  const plain = await openWithVaultKeyAead({
    cleanKey: prep.cleanKey,
    hkdfInfo: prep.hkdfInfo,
    aad: prep.aad,
    saltB64: prep.saltB64,
    ivB64: prep.ivB64,
    ctB64: prep.ctB64,
  });
  if (plain === null) return null;
  const verified = callCoreWasm<{ ok: boolean; value?: string }>('hub_secrets_verify_unseal', {
    name: row.name,
    plaintext: plain,
  });
  return verified.ok && typeof verified.value === 'string' ? verified.value : null;
}

/** `cleanKey` is a string, or a function asked only when there are stored rows to decrypt (null: key unusable). */
async function loadOverlay(
  store: HubSecretsStore,
  cleanKey: string | (() => string | null),
  cacheKey: HubCacheKey,
  now: number,
): Promise<OverlayCacheEntry> {
  const cached = getOverlayCache(cacheKey);
  if (cached && cached.expiresAt > now) return cached;
  const pending = getOverlayInflight(cacheKey);
  if (pending) return pending;
  const gen = overlayGeneration;
  const p = (async () => {
    const rows = await store.listHubSecretRows();
    const values: Record<string, string> = {};
    const failed: string[] = [];
    const key = rows.length === 0 ? '' : typeof cleanKey === 'string' ? cleanKey : cleanKey();
    // No usable key: apply nothing, and cache nothing, so a later call with a valid key still loads the rows.
    if (key === null) return { expiresAt: 0, values, failed };
    for (const row of rows) {
      const value = await decryptRow(key, row);
      if (value === null) {
        failed.push(row.name);
      } else {
        values[row.name] = value;
      }
    }
    const entry: OverlayCacheEntry = { expiresAt: now + HUB_SECRETS_CACHE_TTL_MS, values, failed };
    if (gen === overlayGeneration) setOverlayCache(cacheKey, entry);
    return entry;
  })();
  setOverlayInflight(cacheKey, p);
  try {
    return await p;
  } finally {
    deleteOverlayInflight(cacheKey, p);
  }
}

/**
 * Returns a shallow copy of `env` where decrypted overrides win over deployment env values. No-op (returns `env`
 * itself) when VAULT_MASTER_KEY is unset/invalid or there are no overrides. Rows that fail to decrypt (rotated key,
 * tampered/swapped ciphertext) are skipped so the env value stays in effect.
 */
export async function applyHubSecretOverlay<E extends object>(
  env: E,
  store: HubSecretsStore,
  vaultMasterKey: string | undefined,
  opts: { cacheKey?: HubCacheKey; now?: number } = {},
): Promise<E> {
  const lazyKey = () => {
    const key = validateVaultMasterKey(vaultMasterKey);
    return key.ok ? key.key : null;
  };
  let entry: OverlayCacheEntry;
  try {
    entry = await loadOverlay(store, lazyKey, opts.cacheKey ?? 'default', opts.now ?? Date.now());
  } catch {
    return env;
  }
  const names = Object.keys(entry.values);
  if (names.length === 0) return env;
  return { ...env, ...entry.values } as E;
}

interface HubBindingEnv {
  AGENT_HUB?: { idFromName(name: string): unknown; get(id: unknown): unknown };
  HUB_SHARDS?: string;
  VAULT_MASTER_KEY?: string;
}

/** Primary-shard `AgentHubDO` stub as a `HubSecretsStore` (its RPC method names match the port), or null. */
function hubSecretsStoreFromBinding(env: object): HubSecretsStore | null {
  const e = env as HubBindingEnv;
  if (!e.AGENT_HUB) return null;
  const [shard] = hubShardNames(e.HUB_SHARDS);
  return e.AGENT_HUB.get(e.AGENT_HUB.idFromName(shard)) as HubSecretsStore;
}

/**
 * Request/workflow entry helper: overlays `hub_secrets` onto `env` using the env's own AGENT_HUB binding (primary
 * shard) and VAULT_MASTER_KEY. Never throws; any failure leaves the deployment env authoritative.
 */
export async function applyHubSecretOverlayFromBinding<E extends object>(env: E): Promise<E> {
  const e = env as HubBindingEnv;
  if (typeof e.VAULT_MASTER_KEY !== 'string' || !e.VAULT_MASTER_KEY) return env;
  try {
    const store = hubSecretsStoreFromBinding(env);
    if (!store) return env;
    return await applyHubSecretOverlay(env, store, e.VAULT_MASTER_KEY, { cacheKey: e.AGENT_HUB as object });
  } catch {
    return env;
  }
}

export async function setHubSecret(params: {
  store: HubSecretsStore;
  vaultMasterKey: string | undefined;
  name: string;
  value: string;
  actorUserId: string;
  now?: number;
}): Promise<{ ok: true; name: string; fingerprint: string; updatedAt: number; updatedBy: string } | HubSecretFailure> {
  const valueSha256 = typeof params.value === 'string' ? await sha256Hex(params.value.trim()) : '';
  const prep = callCoreWasm<
    | HubSecretFailure
    | {
        ok: true;
        name: string;
        cleanKey: string;
        hkdfInfo: string;
        aad: string;
        plaintext: string;
        envelopeVersion: string;
        normalizedValue: string;
        fingerprint: string;
        updatedBy: string;
      }
  >('hub_secrets_prepare_seal', {
    vaultMasterKey: params.vaultMasterKey ?? '',
    name: params.name,
    value: params.value,
    valueSha256,
    actorUserId: params.actorUserId ?? '',
  });
  if (!prep.ok) return prep;
  const sealed = await sealWithVaultKeyAead({
    cleanKey: prep.cleanKey,
    hkdfInfo: prep.hkdfInfo,
    aad: prep.aad,
    plaintext: prep.plaintext,
  });
  const updatedAt = params.now ?? Date.now();
  await params.store.putHubSecretRow({
    name: prep.name,
    ciphertext: `${prep.envelopeVersion}.${sealed.saltB64}.${sealed.ivB64}.${sealed.ctB64}`,
    updatedAt,
    updatedBy: prep.updatedBy,
    fingerprint: prep.fingerprint,
  });
  invalidateHubSecretsCache();
  return { ok: true, name: prep.name, fingerprint: prep.fingerprint, updatedAt, updatedBy: prep.updatedBy };
}

export async function deleteHubSecret(params: {
  store: HubSecretsStore;
  vaultMasterKey: string | undefined;
  name: string;
}): Promise<{ ok: true; name: string; deleted: boolean } | HubSecretFailure> {
  const valid = callCoreWasm<HubSecretFailure | { ok: true; name: string }>('hub_secrets_validate_name', {
    vaultMasterKey: params.vaultMasterKey ?? '',
    name: params.name,
  });
  if (!valid.ok) return valid;
  const deleted = await params.store.deleteHubSecretRow(valid.name);
  invalidateHubSecretsCache();
  return { ok: true, name: valid.name, deleted: Boolean(deleted) };
}

/**
 * Admin status for every managed + bootstrap name. Never includes secret values: secrets show only a fingerprint,
 * bootstrap names only set/unset. Plain-config names include their effective value (decrypting overrides needs
 * `vaultMasterKey`; without it, plain overrides report `value: null`).
 */
export async function listHubSecretStatus(
  env: Record<string, unknown>,
  store: HubSecretsStore,
  opts: { vaultMasterKey?: string; cacheKey?: HubCacheKey; now?: number } = {},
): Promise<HubSecretStatus[]> {
  const catalog = getHubSecretCatalog();
  const plain = new Set(catalog.plainConfig);
  const envProbes: Array<{ name: string; fingerprint: string; plainValue?: string }> = [];
  for (const name of catalog.managed) {
    const raw = env[name];
    if (typeof raw !== 'string' || raw.trim() === '') continue;
    const trimmed = raw.trim();
    envProbes.push({
      name,
      fingerprint: await sha256Hex(trimmed),
      ...(plain.has(name) ? { plainValue: trimmed } : {}),
    });
  }
  for (const name of catalog.bootstrap) {
    const raw = env[name];
    if (typeof raw === 'string' && raw.trim() !== '') envProbes.push({ name, fingerprint: '' });
  }
  const rows = await store.listHubSecretRows();
  let plainOverrides: Record<string, string> = {};
  if (opts.vaultMasterKey !== undefined && rows.some((r) => plain.has(r.name))) {
    const key = validateVaultMasterKey(opts.vaultMasterKey);
    if (key.ok) {
      try {
        plainOverrides = (await loadOverlay(store, key.key, opts.cacheKey ?? 'default', opts.now ?? Date.now())).values;
      } catch {
        plainOverrides = {};
      }
    }
  }
  const overrides = rows.map((r) => ({
    name: r.name,
    fingerprint: r.fingerprint,
    updatedAt: r.updatedAt,
    updatedBy: r.updatedBy,
    ...(plain.has(r.name) && typeof plainOverrides[r.name] === 'string' ? { plainValue: plainOverrides[r.name] } : {}),
  }));
  return callCoreWasm<{ secrets: HubSecretStatus[] }>('hub_secrets_build_status', { env: envProbes, overrides }).secrets;
}
