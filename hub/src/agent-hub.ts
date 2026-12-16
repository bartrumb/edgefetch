/**
 * Pure coordination engine for outbound Home Assistant OS remote crawler nodes (`AgentHubEngine`) and the router that
 * hands every fetch call to them (`routeFetchToNodes`). The hub itself never requests a site.
 *
 * Routing, Public-IP Load Splitting, Sticky Host Affinity & Polite 429 Failover:
 *  - Public-IP-Aware Load Splitting + Host-Sticky Affinity (Tier 1 Primary):
 *    Connected nodes report CPU architecture, EdgeFetch/Go version, and verified public egress IP (`cf-connecting-ip`).
 *    New origin hosts are assigned to the Least-Recently-Used `publicIp` egress group first (and LRU node within that IP
 *    group), then pinned to that node for 30 minutes (`HOST_STICKY_TTL_MS`) so requests to a single origin reuse one
 *    consistent IP + warm HTTP/2 connection instead of rotating addresses across sequential calls.
 *  - Bounded Per-Host Concurrency + Race-Free Pacing:
 *    At most `maxHostConcurrency` (default 5) calls touching one origin host hold a FIFO slot at once (`withHostSlots`).
 *    Each slot holder then passes a short in-DO FIFO pacing mutex (`withHostLocks`) that awaits and re-stamps
 *    `hostNextAllowed` (`pauseMs`, 1s default, or `Retry-After`) atomically, so dispatch starts to one host stay spaced
 *    and overlapping calls never sleep together and burst it. A pinned node that cannot start the job yet overflows the
 *    call to a node that can, without moving the pin.
 *  - Parallel Jobs Per Node:
 *    A node announces how many jobs it runs at once (`maxJobs`, 1 when it announces none, at most `MAX_NODE_JOBS`). Jobs
 *    for the same site never overlap on one node, and one slot stays free of renders (`canJoinNode`).
 *  - Polite HTTP `429` Cooldown + Wait Before Failover To Another Node:
 *    When an origin returns HTTP `429` (`outcome !== 'challenge'`), `AgentHubEngine` cools down both `siteId` and
 *    `ip:<publicIp>` in SQLite (`site_cooldowns`). Before any failover node
 *    re-attempts that host, the coordinator waits out the origin's full `Retry-After` header (or `15s` default throttle
 *    pause when `Retry-After` is absent). If `Retry-After` exceeds the caller's remaining `maxSeconds` budget, the `429`
 *    is returned directly to the caller without failing over to another IP.
 */
import { sameBytes, SITE_ID_PATTERN } from './auth';
import { validatePublicHttpsTargetUrl } from './overflow';
import { RELAY_TIMEOUT_MS, type RelayReplyBody, type RelayRequestBody } from './node-relay';
import { compareSemver, normalizeSemverVersion } from './update-check';
import { isChallengeWireItem } from './twin-transport';
import type { ArtifactSetSummary } from './artifact-set';
import type { ArtifactSetPartAuthorization } from './storage';
import { callCoreWasm } from './wasm-bridge';

export interface FleetPlanResult {
  order?: string[];
  mergedStats?: Record<string, SiteStatsRecord>;
  foldedStats?: SiteStatsRecord;
  nextStamp?: number;
  shardOrder?: string[];
}

export function runFleetPlan(req: Record<string, unknown>): FleetPlanResult {
  return callCoreWasm<FleetPlanResult>('fleet_plan', req);
}

export const DEFAULT_429_COOLDOWN_MS = 5 * 60_000; // 5m per-site/IP 429 cooldown when Retry-After is shorter/absent
export const DEFAULT_429_NO_HEADER_WAIT_MS = 15_000; // 15s shared host wait before failover when 429 lacks Retry-After
export const HOST_STICKY_TTL_MS = 30 * 60_000; // 30m sliding host -> site affinity (prevents single-store IP rotation)
const MIN_COOLDOWN_MS = 10_000;
export const MAX_COOLDOWN_MS = 60 * 60_000;
export const MAX_REPLY_BYTES = 20 << 20; // 20 MiB decompressed cap
export const MAX_WS_FRAME_BYTES = 1 << 20; // 1 MiB Go WebSocket control-frame cap
export const MAX_CALL_UTF8_BYTES = MAX_WS_FRAME_BYTES - 8_192; // Leaves 8 KiB headroom for dispatch JSON envelope
const MIN_JOB_TIMEOUT_MS = 5_000;
const MAX_JOB_TIMEOUT_MS = 300_000;
const DEFAULT_CROSS_NODE_PAUSE_MS = 1_000;
const MAX_TRACKED_HOSTS = 512;
export const MAX_HOST_QUEUE_DEPTH = 16;
/**
 * Default ceiling on calls in flight to one origin host at once, across all worker nodes. Dispatch starts to that host
 * stay spaced by `pauseMs` (1s default) or Retry-After, and each Go node runs jobs for one site one after another
 * (`canJoinNode`), so real parallelism per origin is min(this, connected nodes).
 */
export const DEFAULT_MAX_HOST_CONCURRENCY = 5;
/** Times a bucket gives its pacing turn back because its node got busy during the pause, before it queues anyway. */
const MAX_PACE_NODE_RETRIES = 3;
/** Hard cap on jobs one node runs at once, whatever it announces. Same as `agent.MaxJobsCeiling` in Go. */
export const MAX_NODE_JOBS = 4;
const utf8Encoder = new TextEncoder();

export class PermanentJobError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = 'PermanentJobError';
    this.status = status;
    this.code = code;
  }
}

export interface AgentAttachment {
  siteId: string;
  arch: string;
  version?: string;
  goVersion?: string;
  browserVersion?: string;
  browserSandbox?: 'on' | 'off' | 'unknown';
  trackerListVersion?: string;
  publicIp?: string;
  capabilities?: string[];
  /** Jobs this node runs at once, as announced and clamped to `MAX_NODE_JOBS`. Absent means 1. */
  maxJobs?: number;
  connectedAt: number;
  lastJobAt: number;
  jobsOk: number;
  jobsErr: number;
  replaced?: boolean;
}

export interface ArtifactDispatchPolicy {
  /** `sets` allows only artifact sets; nodes that do not know them ignore the policy. */
  mode: 'r2' | 'sets';
  retention: 'transient' | 'stored';
  maxContentBytes: number;
  /** Bodies over the byte cap may be stored as artifact sets. Sent only to nodes with `artifact-sets-v1`. */
  sets?: { maxBytes: number };
  /** Store sets in this user's private namespace. Never sent to the node. */
  setUserId?: string;
}

export interface AuthorizeArtifactUploadParams {
  jobId: string;
  jobNonce: string;
  siteId: string;
  requestId: string;
  blobSha256?: string;
  confirmOnly?: boolean;
  retention: string;
  storedBytes: number;
  contentBytes: number;
  setPart?: ArtifactSetPartAuthorization['setPart'];
  setContent?: string;
  setIndex?: ArtifactSetPartAuthorization['setIndex'];
}

export type AuthorizeArtifactUploadResult =
  | { ok: true; setUserId?: string }
  | { ok: false; status: number; error: string };

const MAX_JOB_ARTIFACT_OBJECTS = 400;
const MAX_JOB_STORED_BYTES = 128 << 20; // 128 MiB gzipped per job
const MAX_JOB_CONTENT_BYTES = 512 << 20; // 512 MiB logical uncompressed per job

export interface HubSocketLike {
  readyState?: number;
  send(message: string): void;
  close(code?: number, reason?: string): void;
  serializeAttachment(value: AgentAttachment): void;
  deserializeAttachment(): unknown;
}

/** Represents a temporary per-host `429` cooldown on a specific remote `siteId` or `ip:<publicIp>`. */
export interface AffinityPin {
  host: string;
  siteId: string;
  expiresAt: number;
}

export interface CooldownStore {
  isCooledDown(host: string, siteId: string, now: number): boolean;
  setCooldown(host: string, siteId: string, expiresAt: number): void;
  clearSite(siteId: string): void;
  listPins(now: number): AffinityPin[];
  clearAll(): void;
}

/**
 * Persists per-host pacing / `Retry-After` windows (`nextAllowedAt` epoch ms) in Durable Object SQLite so a DO
 * hibernation wakeup or restart never forgets an origin's active `Retry-After` window.
 */
export interface HostWindowStore {
  getNextAllowed(host: string, now: number): number;
  setNextAllowed(host: string, nextAllowedAt: number): void;
  clearAll(): void;
}

export interface AffinityStore {
  getStickySite(host: string, now: number): string | null;
  setStickyHost(host: string, siteId: string, expiresAt: number): void;
  deleteStickyHost(host: string): void;
  clearSite(siteId: string): void;
  clearAll(): void;
}

export interface SiteStatsRecord {
  siteId: string;
  lastJobAt: number;
  jobsOk: number;
  jobsErr: number;
}

/**
 * Persists per-node job telemetry (`lastJobAt`, `jobsOk`, `jobsErr`) in Durable Object SQLite so routine WebSocket
 * reconnects and DO hibernation wakeups neither wipe `/admin` Fleet counters to `0 / 0` nor reset LRU ordering.
 */
export interface SiteStatsStore {
  getStats(siteId: string): SiteStatsRecord | null;
  setStats(record: SiteStatsRecord): void;
  clearAll(): void;
}

export interface HostHealthRecord {
  host: string;
  okCount: number;
  rateLimit429Count: number;
  challengeCount: number;
  error5xxCount: number;
  rateLimitStreak: number;
  ewmaTtfbMs: number;
  recommendedPauseMs: number;
  lastWafVendor?: string;
  updatedAt: number;
}

export interface HostHealthStore {
  recordOutcome(params: {
    host: string;
    status: number;
    outcome: string;
    ttfbMs?: number;
    retryAfterMs?: number;
    wafVendor?: string;
    now: number;
  }): void;
  getRecommendedPauseMs(host: string): number;
  listHosts(limit?: number): HostHealthRecord[];
  clearAll(): void;
}

export function computeNextHostHealth(
  prev: HostHealthRecord | undefined,
  params: {
    host: string;
    status: number;
    outcome: string;
    ttfbMs?: number;
    retryAfterMs?: number;
    wafVendor?: string;
    now: number;
  },
): HostHealthRecord {
  const host = params.host.toLowerCase();
  const cur: HostHealthRecord = prev
    ? { ...prev }
    : {
        host,
        okCount: 0,
        rateLimit429Count: 0,
        challengeCount: 0,
        error5xxCount: 0,
        rateLimitStreak: 0,
        ewmaTtfbMs: 0,
        recommendedPauseMs: 0,
        updatedAt: params.now,
      };

  const is429 = params.status === 429;
  const isChallenge = params.outcome === 'challenge' || Boolean(params.wafVendor);
  const is5xx = params.status >= 500 && params.status <= 599;
  const isOk = params.outcome === 'ok' && params.status >= 200 && params.status < 400;

  if (is429) {
    cur.rateLimit429Count++;
    cur.rateLimitStreak++;
    const baseWait = Math.max(2_000, params.retryAfterMs && params.retryAfterMs > 0 ? Math.min(30_000, params.retryAfterMs) : 3_000);
    cur.recommendedPauseMs = Math.min(30_000, Math.round(baseWait * Math.pow(2, Math.min(3, cur.rateLimitStreak - 1))));
  } else if (isChallenge) {
    cur.challengeCount++;
    cur.recommendedPauseMs = Math.max(cur.recommendedPauseMs, 5_000);
  } else if (is5xx) {
    cur.error5xxCount++;
    cur.recommendedPauseMs = Math.min(30_000, Math.max(cur.recommendedPauseMs, 2_500));
  } else if (isOk) {
    cur.okCount++;
    if (cur.recommendedPauseMs > 0) {
      const decayed = Math.floor(cur.recommendedPauseMs * 0.7);
      cur.recommendedPauseMs = decayed < 800 ? 0 : decayed;
      if (cur.recommendedPauseMs === 0) cur.rateLimitStreak = 0;
    }
  }

  if (typeof params.ttfbMs === 'number' && Number.isFinite(params.ttfbMs) && params.ttfbMs >= 0) {
    cur.ewmaTtfbMs = cur.ewmaTtfbMs === 0 ? Math.round(params.ttfbMs) : Math.round(cur.ewmaTtfbMs * 0.75 + params.ttfbMs * 0.25);
  }
  if (params.wafVendor) {
    cur.lastWafVendor = params.wafVendor;
  }
  cur.updatedAt = params.now;
  return cur;
}

export function createMemoryHostHealthStore(): HostHealthStore {
  const map = new Map<string, HostHealthRecord>();
  return {
    recordOutcome(params) {
      const k = params.host.toLowerCase();
      if (!k) return;
      const updated = computeNextHostHealth(map.get(k), params);
      map.delete(k);
      map.set(k, updated);
      while (map.size > MAX_TRACKED_HOSTS) {
        const oldest = map.keys().next().value;
        if (oldest === undefined) break;
        map.delete(oldest);
      }
    },
    getRecommendedPauseMs(host) {
      return map.get(host.toLowerCase())?.recommendedPauseMs ?? 0;
    },
    listHosts(limit = 100) {
      return [...map.values()]
        .sort((a, b) => b.updatedAt - a.updatedAt)
        .slice(0, Math.max(1, Math.min(500, limit)));
    },
    clearAll() {
      map.clear();
    },
  };
}

export function createMemorySiteStatsStore(): SiteStatsStore {
  const map = new Map<string, SiteStatsRecord>();
  return {
    getStats(siteId) {
      const hit = map.get(siteId.trim().toLowerCase());
      return hit ? { ...hit } : null;
    },
    setStats(record) {
      const k = record.siteId.trim().toLowerCase();
      if (!k) return;
      const prev = map.get(k);
      const folded = runFleetPlan({ statsList: prev ? [prev, record] : [record] }).foldedStats;
      map.delete(k);
      map.set(k, {
        siteId: k,
        lastJobAt: folded?.lastJobAt ?? Math.max(0, Math.floor(record.lastJobAt || 0)),
        jobsOk: folded?.jobsOk ?? Math.max(0, Math.floor(record.jobsOk || 0)),
        jobsErr: folded?.jobsErr ?? Math.max(0, Math.floor(record.jobsErr || 0)),
      });
      while (map.size > MAX_TRACKED_HOSTS) {
        const oldest = map.keys().next().value;
        if (oldest === undefined) break;
        map.delete(oldest);
      }
    },
    clearAll() {
      map.clear();
    },
  };
}

export function createMemoryAffinityStore(): AffinityStore {
  const map = new Map<string, { siteId: string; expiresAt: number }>();
  return {
    getStickySite(host, now) {
      const k = host.toLowerCase();
      const pin = map.get(k);
      if (!pin) return null;
      if (pin.expiresAt <= now) {
        map.delete(k);
        return null;
      }
      return pin.siteId;
    },
    setStickyHost(host, siteId, expiresAt) {
      const k = host.toLowerCase();
      map.delete(k);
      map.set(k, { siteId: siteId.toLowerCase(), expiresAt });
      while (map.size > MAX_TRACKED_HOSTS) {
        const oldest = map.keys().next().value;
        if (oldest === undefined) break;
        map.delete(oldest);
      }
    },
    deleteStickyHost(host) {
      map.delete(host.toLowerCase());
    },
    clearSite(siteId) {
      const want = siteId.toLowerCase();
      for (const [k, v] of map.entries()) {
        if (v.siteId === want) map.delete(k);
      }
    },
    clearAll() {
      map.clear();
    },
  };
}

export function createMemoryHostWindowStore(): HostWindowStore {
  const map = new Map<string, number>();
  return {
    getNextAllowed(host, now) {
      const k = host.toLowerCase();
      const nextAt = map.get(k);
      if (nextAt === undefined) return 0;
      if (nextAt <= now) {
        map.delete(k);
        return 0;
      }
      return nextAt;
    },
    setNextAllowed(host, nextAllowedAt) {
      const k = host.toLowerCase();
      const prev = map.get(k) ?? 0;
      if (nextAllowedAt > prev) {
        map.delete(k);
        map.set(k, nextAllowedAt);
      }
      while (map.size > MAX_TRACKED_HOSTS) {
        const oldest = map.keys().next().value;
        if (oldest === undefined) break;
        map.delete(oldest);
      }
    },
    clearAll() {
      map.clear();
    },
  };
}

export function createMemoryCooldownStore(): CooldownStore {
  const map = new Map<string, { host: string; siteId: string; expiresAt: number }>();
  const keyOf = (host: string, siteId: string) => `${host.toLowerCase()}|${siteId.toLowerCase()}`;
  return {
    isCooledDown(host, siteId, now) {
      const k = keyOf(host, siteId);
      const row = map.get(k);
      if (!row) return false;
      if (row.expiresAt <= now) {
        map.delete(k);
        return false;
      }
      return true;
    },
    setCooldown(host, siteId, expiresAt) {
      const h = host.toLowerCase();
      const s = siteId.toLowerCase();
      map.set(keyOf(h, s), { host: h, siteId: s, expiresAt });
    },
    clearSite(siteId) {
      const want = siteId.toLowerCase();
      for (const [k, v] of map.entries()) {
        if (v.siteId === want) map.delete(k);
      }
    },
    listPins(now) {
      const out: AffinityPin[] = [];
      for (const [k, row] of map.entries()) {
        if (row.expiresAt <= now) {
          map.delete(k);
        } else {
          out.push({ host: row.host, siteId: row.siteId, expiresAt: row.expiresAt });
        }
      }
      return out.sort((a, b) => a.host.localeCompare(b.host) || a.siteId.localeCompare(b.siteId));
    },
    clearAll() {
      map.clear();
    },
  };
}

/** Parses an RFC 9110 `Retry-After` header into exact uncapped milliseconds (`null` when absent or invalid). */
export function parseExactRetryAfterMs(rawRetryAfter: unknown, now: number): number | null {
  if (typeof rawRetryAfter !== 'string' || !rawRetryAfter.trim()) return null;
  const trimmed = rawRetryAfter.trim();
  if (/^\d+$/.test(trimmed)) {
    const secs = Number(trimmed);
    return Number.isFinite(secs) && secs >= 0 ? secs * 1_000 : null;
  }
  const parsedDate = Date.parse(trimmed);
  if (Number.isFinite(parsedDate)) {
    return Math.max(0, parsedDate - now);
  }
  return null;
}

export function parseRetryAfterCooldownMs(rawRetryAfter: unknown, now: number): number {
  const exact = parseExactRetryAfterMs(rawRetryAfter, now);
  if (exact !== null) {
    return Math.min(MAX_COOLDOWN_MS, Math.max(MIN_COOLDOWN_MS, exact));
  }
  return DEFAULT_429_COOLDOWN_MS;
}

interface JobReply {
  bodyText: string;
  authorizedBlobs: Set<string>;
  sets: Map<string, ArtifactSetSummary>;
}

interface PendingJob {
  jobId: string;
  jobNonce: string;
  siteId: string;
  ws: HubSocketLike;
  timer: ReturnType<typeof setTimeout>;
  requestIds: Set<string>;
  authorizedBlobs: Set<string>;
  /** Verified set blocks (blob -> `<contentSha256>:<bytes>`) and accepted indexes (set ID -> hub-computed summary). */
  setBlocks: Map<string, string>;
  sets: Map<string, ArtifactSetSummary>;
  artifactPolicy?: ArtifactDispatchPolicy;
  uploadedObjects: number;
  uploadedStoredBytes: number;
  uploadedContentBytes: number;
  resolve: (res: JobReply) => void;
  reject: (err: Error) => void;
}

export type AgentDispatchResult =
  | {
      ok: true;
      siteId: string;
      bodyText: string;
      retryAfterBudgetExceeded?: boolean;
      /**
       * Time this call spent queued before a node worked on it: `hostMs` behind other calls to the same origin
       * (FIFO per-host lock + `pauseMs` / Retry-After pacing, H5) and `nodeMs` behind other jobs on the chosen
       * worker node (H1). Lets callers tell politeness queueing apart from a slow fetch.
       */
      queueWaitMs?: { hostMs: number; nodeMs: number };
    }
  | {
      ok: false;
      status: number;
      error: string;
      message: string;
      retryAfterBudgetExceeded?: boolean;
      retryAfterSec?: number;
    };

export interface CompleteJobResult {
  ok: boolean;
  status: number;
  error?: string;
}

function isAttachment(v: unknown): v is AgentAttachment {
  if (!v || typeof v !== 'object') return false;
  const a = v as Record<string, unknown>;
  return typeof a.siteId === 'string' && typeof a.connectedAt === 'number' && a.replaced !== true;
}

/** Nodes answer `relay` messages with their built-in Go hub from this version on (internal/agent/relay.go). */
export const MIN_RELAY_NODE_VERSION = '2.8.37';
/** The node allows 120 s per relayed request, plus the reply upload. */
export const NODE_RELAY_TIMEOUT_MS = RELAY_TIMEOUT_MS;

/**
 * An adapter source (twin request, id `twin-…`) that timed out at the site is not sent to another node: the other node
 * waits on the same slow site, and the scrape already falls back to the page itself. Production traces showed a
 * 30 s Europe PMC timeout followed by a 14 s second attempt on the other node before the 2 s page fallback.
 */
export function isAdapterSourceTimeout(req: unknown, problem: unknown): boolean {
  const id = (req as { id?: unknown } | undefined)?.id;
  if (typeof id !== 'string' || !id.startsWith('twin-')) return false;
  // Nodes up to 2.8.63 report their per-request timer on a site feed as "context canceled", not as a deadline.
  return /context deadline exceeded|context canceled|Client\.Timeout|timeout awaiting response headers/i.test(String(problem ?? ''));
}

export interface NodeRelayResult {
  siteId: string;
  reply: RelayReplyBody;
}

function nodeSupportsRelay(version: string | undefined): boolean {
  const v = normalizeSemverVersion(version);
  return v !== null && compareSemver(v, MIN_RELAY_NODE_VERSION) >= 0;
}

function relayErrorReply(status: number, code: string): RelayReplyBody {
  return { status, headers: { 'content-type': 'application/json' }, bodyB64: btoa(JSON.stringify({ ok: false, error: code })) };
}

function relayReplyError(reply: RelayReplyBody): string | null {
  if (!reply.bodyB64 || reply.bodyB64.length > 4096) return null;
  try {
    const parsed = JSON.parse(atob(reply.bodyB64)) as { error?: unknown };
    return typeof parsed.error === 'string' ? parsed.error : null;
  } catch {
    return null;
  }
}

function isOpenSocket(ws: HubSocketLike): boolean {
  return typeof ws.readyState !== 'number' || ws.readyState === 1;
}

function retireSocket(ws: HubSocketLike, reason: string): void {
  const raw = ws.deserializeAttachment();
  if (raw && typeof raw === 'object') {
    ws.serializeAttachment({ ...(raw as AgentAttachment), replaced: true });
  }
  try {
    ws.close(1000, reason);
  } catch {
    // already closed
  }
}

function sanitizeArch(raw: string | null | undefined): string {
  const clean = (raw ?? '').trim().toLowerCase();
  return /^[a-z0-9_-]{1,24}$/.test(clean) ? clean : 'unknown';
}

function sanitizeVersion(raw: string | null | undefined): string | undefined {
  const clean = (raw ?? '').trim().replace(/^v/i, '');
  return /^[0-9A-Za-z._+-]{1,32}$/.test(clean) ? clean : undefined;
}

function sanitizeGoVersion(raw: string | null | undefined): string | undefined {
  const clean = (raw ?? '').trim();
  return /^(?:go|mv3-)[0-9A-Za-z._+-]{1,28}$/i.test(clean) ? clean : undefined;
}

function sanitizeBrowserVersion(raw: string | null | undefined): string | undefined {
  const clean = (raw ?? '').trim();
  if (!clean || clean.length > 96 || /[\r\n\0<>]/.test(clean)) return undefined;
  return /^[A-Za-z0-9._/: ()+-]{1,96}$/.test(clean) ? clean : undefined;
}

function sanitizeBrowserSandbox(raw: unknown): 'on' | 'off' | 'unknown' | undefined {
  if (typeof raw === 'boolean') return raw ? 'on' : 'off';
  if (typeof raw !== 'string') return undefined;
  const clean = raw.trim().toLowerCase();
  if (clean === 'on' || clean === 'true' || clean === '1' || clean === 'enabled') return 'on';
  if (clean === 'off' || clean === 'false' || clean === '0' || clean === 'disabled') return 'off';
  if (clean === 'unknown') return 'unknown';
  return undefined;
}

function sanitizeCapabilities(raw?: string | string[] | null): string[] | undefined {
  if (!raw) return undefined;
  const items = Array.isArray(raw) ? raw : raw.split(',');
  const clean = [
    ...new Set(
      items
        .map((s) => (typeof s === 'string' ? s.trim().toLowerCase() : ''))
        .filter((s) => /^[a-z0-9_-]{1,32}$/.test(s)),
    ),
  ];
  return clean.length > 0 ? clean : undefined;
}

/** A node's announced job capacity is untrusted: anything but a positive whole number counts as not announced. */
function sanitizeMaxJobs(raw: unknown): number | undefined {
  const text = typeof raw === 'number' || typeof raw === 'string' ? String(raw).trim() : '';
  const n = /^\d+$/.test(text) ? Number(text) : 0;
  return n >= 1 ? Math.min(n, MAX_NODE_JOBS) : undefined;
}

function jobCapacity(att: AgentAttachment): number {
  return sanitizeMaxJobs(att.maxJobs) ?? 1;
}

/**
 * What decides whether a job may run next to others on one node. Mirrors `agent.JobShape` (internal/agent/slots.go),
 * which the node enforces itself: the hub keeps a job that cannot start yet in its own queue, where it may still go to
 * another node and where its timer has not started.
 */
interface NodeJob {
  keys: string[];
  mayRender: boolean;
}

interface NodeTurn {
  job: NodeJob;
  start: () => void;
}

type FetchRequestShape = { url?: unknown; [k: string]: unknown };

/** Mirrors `agent.ShapeOf`. */
function nodeJobOf(requests: ReadonlyArray<FetchRequestShape | undefined>, att: AgentAttachment): NodeJob {
  const keys = new Set<string>();
  let mayRender = false;
  for (const r of requests) {
    const host = extractPrimaryHost(r?.url);
    if (host) keys.add(`site:${host.replace(/^www\./, '')}`);
    const interact = r?.interact as { sessionId?: unknown } | null | undefined;
    if (typeof interact?.sessionId === 'string' && interact.sessionId) keys.add(`session:${interact.sessionId}`);
    const mode = typeof r?.renderMode === 'string' ? r.renderMode.toLowerCase() : '';
    if (r?.kind === 'render' || interact || mode === 'always' || mode === 'auto') mayRender = true;
  }
  return { keys: [...keys], mayRender: mayRender && Boolean(att.capabilities?.includes('browser-v1')) };
}

function sharesKey(a: NodeJob, b: NodeJob): boolean {
  return a.keys.some((k) => b.keys.includes(k));
}

/** Mirrors `agent.JobShape.CanJoin`: a free slot, no shared site, and one slot left for jobs that do not render. */
function canJoinNode(job: NodeJob, running: NodeJob[], capacity: number): boolean {
  if (running.length >= capacity || running.some((r) => sharesKey(r, job))) return false;
  return !job.mayRender || capacity === 1 || running.filter((r) => r.mayRender).length < capacity - 1;
}

/** Moves every waiting entry that may start to `running`, in order. An entry never overtakes one for the same site. */
function startJobs<T>(running: T[], waiting: T[], jobOf: (entry: T) => NodeJob, capacity: number): { running: T[]; waiting: T[] } {
  const started = [...running];
  const left: T[] = [];
  for (const entry of waiting) {
    const job = jobOf(entry);
    if (canJoinNode(job, started.map(jobOf), capacity) && !left.some((w) => sharesKey(jobOf(w), job))) started.push(entry);
    else left.push(entry);
  }
  return { running: started, waiting: left };
}

export function sanitizePublicIp(raw: string | null | undefined): string | undefined {
  const first = (raw ?? '').split(',')[0]?.trim() ?? '';
  if (!first || first.length > 45) return undefined;
  if (/^[0-9]{1,3}(\.[0-9]{1,3}){3}$/.test(first) || /^[0-9a-fA-F:]+$/.test(first)) {
    return first.toLowerCase();
  }
  return undefined;
}

export function extractPrimaryHost(rawUrl: unknown): string | null {
  if (typeof rawUrl !== 'string' || !rawUrl) return null;
  try {
    return new URL(rawUrl).hostname.toLowerCase().replace(/\.+$/, '') || null;
  } catch {
    return null;
  }
}

export function extractDistinctHostsFromBody(rawBody: string): string[] {
  try {
    const parsed = JSON.parse(rawBody) as { requests?: Array<{ url?: unknown }> };
    if (!Array.isArray(parsed.requests)) return [];
    const set = new Set<string>();
    for (const r of parsed.requests) {
      const h = extractPrimaryHost(r?.url);
      if (h) set.add(h);
    }
    return [...set].sort();
  } catch {
    return [];
  }
}

export interface CrawlResultItem {
  status?: number;
  outcome?: string;
  retryAfter?: string;
  truncated?: boolean;
  bodyOmitted?: boolean;
  body?: string;
  bodyEncoding?: 'utf-8' | 'base64';
  contentSha256?: string;
  [k: string]: unknown;
}

interface CrawlReplyShape {
  results?: CrawlResultItem[];
  summary?: {
    total: number;
    byOutcome: Record<string, number>;
    byStatus: Record<string, number>;
  };
  durationMs?: number;
}

export function recomputeSummary(results: CrawlResultItem[]) {
  const byOutcome: Record<string, number> = {};
  const byStatus: Record<string, number> = {};
  for (const r of results) {
    if (!r || typeof r !== 'object') continue;
    const outcome = String(r.outcome ?? 'error');
    const status = String(r.status ?? 0);
    byOutcome[outcome] = (byOutcome[outcome] ?? 0) + 1;
    byStatus[status] = (byStatus[status] ?? 0) + 1;
  }
  return { total: results.length, byOutcome, byStatus };
}

export interface AgentHubDeps {
  getSockets: (tag?: string) => HubSocketLike[];
  cooldowns: CooldownStore;
  hostWindows?: HostWindowStore;
  affinities?: AffinityStore;
  hostHealth?: HostHealthStore;
  siteStats?: SiteStatsStore;
  selfHost?: string;
  now?: () => number;
  uuid?: () => string;
  sleep?: (ms: number) => Promise<void>;
  /** Max calls in flight per origin host across all nodes (default `DEFAULT_MAX_HOST_CONCURRENCY`; 1 = strict serial). */
  maxHostConcurrency?: number;
}

export class AgentHubEngine {
  private readonly getSockets: (tag?: string) => HubSocketLike[];
  private readonly cooldowns: CooldownStore;
  private readonly hostWindows: HostWindowStore;
  private readonly affinities: AffinityStore;
  private readonly hostHealth: HostHealthStore;
  private readonly siteStats: SiteStatsStore;
  private readonly selfHost?: string;
  private readonly now: () => number;
  private readonly uuid: () => string;
  private readonly sleep: (ms: number) => Promise<void>;
  private readonly pending = new Map<string, PendingJob>();
  private readonly hostLocks = new Map<string, Promise<void>>();
  private readonly hostLockDepth = new Map<string, number>();
  private readonly nodeSlots = new Map<string, { capacity: number; running: NodeTurn[]; waiting: NodeTurn[] }>();
  private readonly hostSlots = new Map<string, { active: number; waiters: Array<() => void> }>();
  private readonly maxHostConcurrency: number;
  /** Nodes chosen by a dispatch round that has not yet finished its job (claimed synchronously at selection). */
  private readonly nodeClaims = new Map<string, NodeJob[]>();
  private activeTrackerListVersion: string | null = null;
  private activeTrackerListFrames: string[] = [];
  private readonly pendingRelays = new Map<string, { nonce: string; siteId: string; resolve: (r: RelayReplyBody) => void }>();
  private lastIssuedJobStamp = 0;

  constructor(deps: AgentHubDeps) {
    this.getSockets = deps.getSockets;
    this.cooldowns = deps.cooldowns;
    this.hostWindows = deps.hostWindows ?? createMemoryHostWindowStore();
    this.affinities = deps.affinities ?? createMemoryAffinityStore();
    this.hostHealth = deps.hostHealth ?? createMemoryHostHealthStore();
    this.siteStats = deps.siteStats ?? createMemorySiteStatsStore();
    this.selfHost = deps.selfHost;
    this.now = deps.now ?? Date.now;
    this.uuid = deps.uuid ?? (() => crypto.randomUUID());
    const maxConc = Math.floor(deps.maxHostConcurrency ?? DEFAULT_MAX_HOST_CONCURRENCY);
    this.maxHostConcurrency = Number.isFinite(maxConc)
      ? Math.min(MAX_HOST_QUEUE_DEPTH, Math.max(1, maxConc))
      : DEFAULT_MAX_HOST_CONCURRENCY;
    this.sleep =
      deps.sleep ??
      (deps.now
        ? async () => undefined
        : (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms)));
  }

  private recordSocketJob(ws: HubSocketLike, fallback: AgentAttachment, kind: 'start' | 'ok' | 'err', floor = 0): AgentAttachment {
    const raw = ws.deserializeAttachment();
    const base: AgentAttachment = isAttachment(raw) ? { ...raw } : { ...fallback };
    const stored = this.siteStats.getStats(base.siteId);
    const plan = runFleetPlan({
      statsList: stored ? [base, stored] : [base],
      ...(kind !== 'err' ? { now: this.now(), lastStamp: this.lastIssuedJobStamp, floor } : {}),
    });
    const folded = plan.foldedStats ?? base;
    const nextStamp = plan.nextStamp ?? folded.lastJobAt;
    if (nextStamp > this.lastIssuedJobStamp) this.lastIssuedJobStamp = nextStamp;
    const fresh: AgentAttachment = {
      ...base,
      lastJobAt: kind === 'err' ? folded.lastJobAt : nextStamp,
      jobsOk: folded.jobsOk + (kind === 'ok' ? 1 : 0),
      jobsErr: folded.jobsErr + (kind === 'err' ? 1 : 0),
    };
    this.siteStats.setStats({ siteId: fresh.siteId, lastJobAt: fresh.lastJobAt, jobsOk: fresh.jobsOk, jobsErr: fresh.jobsErr });
    ws.serializeAttachment(fresh);
    return fresh;
  }

  private recordHostPacing(host: string | null, nextAllowedAt: number): void {
    if (!host) return;
    const clamped = Math.min(this.now() + MAX_COOLDOWN_MS, nextAllowedAt);
    this.hostWindows.setNextAllowed(host, clamped);
  }

  private getHostNextAllowed(host: string, now: number): number {
    return this.hostWindows.getNextAllowed(host, now);
  }

  private setStickyHost(host: string, siteId: string, now: number): void {
    this.affinities.setStickyHost(host, siteId, now + HOST_STICKY_TTL_MS);
  }

  private getStickySite(host: string, now: number): string | null {
    return this.affinities.getStickySite(host, now);
  }

  /** Serializes concurrent operations per origin host in FIFO order with bounded queue depth and deadline checks (H5). */
  private async withSingleHostLock<T>(host: string, fn: () => Promise<T>, deadlineAt?: number): Promise<T> {
    const depth = this.hostLockDepth.get(host) ?? 0;
    if (depth >= MAX_HOST_QUEUE_DEPTH) {
      throw new PermanentJobError(503, 'host_queue_full', `per-host queue depth (${MAX_HOST_QUEUE_DEPTH}) exceeded for ${host}`);
    }
    if (deadlineAt !== undefined && this.now() >= deadlineAt) {
      throw new PermanentJobError(504, 'timeout', `request deadline expired before acquiring host lock for ${host}`);
    }

    const prev = this.hostLocks.get(host) ?? Promise.resolve();
    this.hostLockDepth.set(host, depth + 1);
    let release!: () => void;
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    const tail = prev.then(() => gate);
    this.hostLocks.set(host, tail);

    let acquired = false;
    try {
      if (deadlineAt !== undefined && !this.now.toString().includes('clock')) {
        const waitMs = Math.max(0, deadlineAt - this.now());
        let timer: ReturnType<typeof setTimeout> | undefined;
        try {
          await Promise.race([
            prev,
            new Promise<never>((_, reject) => {
              timer = setTimeout(
                () => reject(new PermanentJobError(504, 'timeout', `timed out waiting for host lock on ${host}`)),
                waitMs,
              );
            }),
          ]);
        } finally {
          if (timer !== undefined) clearTimeout(timer);
        }
      } else {
        await prev;
      }
      acquired = true;
      if (deadlineAt !== undefined && this.now() >= deadlineAt) {
        throw new PermanentJobError(504, 'timeout', `request deadline expired while queued for ${host}`);
      }
      return await fn();
    } finally {
      const rem = (this.hostLockDepth.get(host) ?? 1) - 1;
      if (rem <= 0) {
        this.hostLockDepth.delete(host);
      } else {
        this.hostLockDepth.set(host, rem);
      }
      release();
      if (acquired && this.hostLocks.get(host) === tail) {
        this.hostLocks.delete(host);
      } else if (!acquired && this.hostLocks.get(host) === tail) {
        this.hostLocks.delete(host);
      }
    }
  }

  async withHostLocks<T>(hosts: string[], fn: () => Promise<T>, deadlineAt?: number): Promise<T> {
    const sorted = [...new Set(hosts.filter(Boolean))].sort();
    if (sorted.length === 0) return fn();
    const runAt = (idx: number): Promise<T> => {
      if (idx >= sorted.length) return fn();
      return this.withSingleHostLock(sorted[idx]!, () => runAt(idx + 1), deadlineAt);
    };
    return runAt(0);
  }

  /**
   * FIFO counting semaphore per origin host: at most `maxHostConcurrency` calls hold a slot at once, waiters are
   * admitted in arrival order, and calls in flight + waiting are bounded by `MAX_HOST_QUEUE_DEPTH` (H5).
   * Spacing between dispatch starts is enforced separately by the short pacing mutex (`withHostLocks`).
   */
  private async withSingleHostSlot<T>(host: string, fn: () => Promise<T>, deadlineAt?: number): Promise<T> {
    let st = this.hostSlots.get(host);
    if (!st) {
      st = { active: 0, waiters: [] };
      this.hostSlots.set(host, st);
    }
    const state = st;
    if (state.active + state.waiters.length >= MAX_HOST_QUEUE_DEPTH) {
      throw new PermanentJobError(503, 'host_queue_full', `per-host queue depth (${MAX_HOST_QUEUE_DEPTH}) exceeded for ${host}`);
    }
    if (deadlineAt !== undefined && this.now() >= deadlineAt) {
      throw new PermanentJobError(504, 'timeout', `request deadline expired before acquiring host slot for ${host}`);
    }
    if (state.active < this.maxHostConcurrency && state.waiters.length === 0) {
      state.active++;
    } else {
      let admit!: () => void;
      const admitted = new Promise<void>((resolve) => {
        admit = resolve;
      });
      state.waiters.push(admit);
      if (deadlineAt !== undefined && !this.now.toString().includes('clock')) {
        let timer: ReturnType<typeof setTimeout> | undefined;
        try {
          await Promise.race([
            admitted,
            new Promise<never>((_, reject) => {
              timer = setTimeout(
                () => {
                  const idx = state.waiters.indexOf(admit);
                  if (idx >= 0) {
                    state.waiters.splice(idx, 1);
                    if (state.active <= 0 && state.waiters.length === 0 && this.hostSlots.get(host) === state) {
                      this.hostSlots.delete(host);
                    }
                    reject(new PermanentJobError(504, 'timeout', `timed out waiting for host slot on ${host}`));
                  }
                },
                Math.max(0, deadlineAt - this.now()),
              );
            }),
          ]);
        } finally {
          if (timer !== undefined) clearTimeout(timer);
        }
      } else {
        await admitted;
      }
    }
    try {
      if (deadlineAt !== undefined && this.now() >= deadlineAt) {
        throw new PermanentJobError(504, 'timeout', `request deadline expired while queued for ${host}`);
      }
      return await fn();
    } finally {
      const next = state.waiters.shift();
      if (next) {
        next(); // hand the slot straight to the next waiter (active count unchanged)
      } else {
        state.active--;
        if (state.active <= 0 && this.hostSlots.get(host) === state) this.hostSlots.delete(host);
      }
    }
  }

  /** Holds one concurrency slot on every host (acquired in sorted order, so overlapping host sets never deadlock). */
  async withHostSlots<T>(hosts: string[], fn: () => Promise<T>, deadlineAt?: number): Promise<T> {
    const sorted = [...new Set(hosts.filter(Boolean))].sort();
    if (sorted.length === 0) return fn();
    const runAt = (idx: number): Promise<T> => {
      if (idx >= sorted.length) return fn();
      return this.withSingleHostSlot(sorted[idx]!, () => runAt(idx + 1), deadlineAt);
    };
    return runAt(0);
  }

  /** True while any job is claimed, queued or in flight on this node. */
  private isSiteBusy(siteId: string): boolean {
    return this.nodeClaims.has(siteId) || this.nodeSlots.has(siteId);
  }

  /** Jobs claimed (in flight or queued) on this node, relative to its job capacity. */
  private nodeLoad(att: AgentAttachment): number {
    return (this.nodeClaims.get(att.siteId)?.length ?? 0) / jobCapacity(att);
  }

  /** Whether `job` would start right away on this node, next to the jobs already claimed there. */
  private wouldStart(att: AgentAttachment, job: NodeJob): boolean {
    const { running, waiting } = startJobs([], this.nodeClaims.get(att.siteId) ?? [], (j) => j, jobCapacity(att));
    return canJoinNode(job, running, jobCapacity(att)) && !waiting.some((w) => sharesKey(w, job));
  }

  private claimNode(siteId: string, job: NodeJob): void {
    this.nodeClaims.set(siteId, [...(this.nodeClaims.get(siteId) ?? []), job]);
  }

  private releaseNodeClaim(siteId: string, job: NodeJob): void {
    const left = (this.nodeClaims.get(siteId) ?? []).filter((j) => j !== job);
    if (left.length > 0) this.nodeClaims.set(siteId, left);
    else this.nodeClaims.delete(siteId);
  }

  /** True when `job` has to wait before this node can take it. */
  private mustWaitForNode(att: AgentAttachment, job: NodeJob): boolean {
    const slots = this.nodeSlots.get(att.siteId);
    if (!slots) return false;
    return (
      slots.waiting.some((w) => sharesKey(w.job, job)) ||
      !canJoinNode(job, slots.running.map((r) => r.job), jobCapacity(att))
    );
  }

  /** Starts every waiting job that may start, in arrival order. Drops the node's record once nothing is left. */
  private startWaitingJobs(siteId: string): void {
    const slots = this.nodeSlots.get(siteId);
    if (!slots) return;
    const next = startJobs(slots.running, slots.waiting, (t) => t.job, slots.capacity);
    const started = next.running.slice(slots.running.length);
    slots.running = next.running;
    slots.waiting = next.waiting;
    if (slots.running.length === 0 && slots.waiting.length === 0) this.nodeSlots.delete(siteId);
    for (const turn of started) turn.start();
  }

  /**
   * Runs `fn` in one of the node's job slots (H1), waiting in arrival order until the job may start there. The job's
   * own timer starts at send, so this wait never eats into it.
   */
  private async withNodeSlot<T>(att: AgentAttachment, job: NodeJob, fn: () => Promise<T>, deadlineAt?: number): Promise<T> {
    const siteId = att.siteId;
    let slots = this.nodeSlots.get(siteId);
    if (!slots) {
      slots = { capacity: 1, running: [], waiting: [] };
      this.nodeSlots.set(siteId, slots);
    }
    slots.capacity = jobCapacity(att);
    let start!: () => void;
    const started = new Promise<void>((resolve) => {
      start = resolve;
    });
    const turn: NodeTurn = { job, start };
    slots.waiting.push(turn);
    this.startWaitingJobs(siteId);
    try {
      if (deadlineAt !== undefined && !this.now.toString().includes('clock')) {
        let timer: ReturnType<typeof setTimeout> | undefined;
        try {
          await Promise.race([
            started,
            new Promise<never>((_, reject) => {
              timer = setTimeout(
                () => reject(new PermanentJobError(504, 'timeout', `timed out waiting for worker node ${siteId}`)),
                Math.max(0, deadlineAt - this.now()),
              );
            }),
          ]);
        } finally {
          if (timer !== undefined) clearTimeout(timer);
        }
      } else {
        await started;
      }
      if (deadlineAt !== undefined && this.now() >= deadlineAt) {
        throw new PermanentJobError(504, 'timeout', `request deadline expired while queued for worker node ${siteId}`);
      }
      return await fn();
    } finally {
      slots.running = slots.running.filter((t) => t !== turn);
      slots.waiting = slots.waiting.filter((t) => t !== turn);
      this.startWaitingJobs(siteId);
    }
  }

  /**
   * Waits inside the FIFO per-host lock until `hostNextAllowed` is reached and stamps `pauseMs` for the upcoming call.
   * Used by remote dispatches so Retry-After / pauseMs is never bypassed.
   */
  async waitForHostWindow(
    hosts: string[],
    pauseMs = DEFAULT_CROSS_NODE_PAUSE_MS,
    budgetDeadlineAt?: number,
  ): Promise<{ ok: true } | { ok: false; retryAfterWaitMs: number }> {
    if (hosts.length === 0) return { ok: true };
    return this.withHostLocks(hosts, async () => {
      const now = this.now();
      let maxWaitMs = 0;
      for (const host of hosts) {
        const nextAt = this.getHostNextAllowed(host, now);
        if (nextAt > now) {
          maxWaitMs = Math.max(maxWaitMs, nextAt - now);
        }
      }
      if (budgetDeadlineAt !== undefined && now + maxWaitMs > budgetDeadlineAt) {
        return { ok: false, retryAfterWaitMs: maxWaitMs };
      }
      if (maxWaitMs > 0) {
        await this.sleep(maxWaitMs);
      }
      const afterSleep = this.now();
      for (const host of hosts) {
        const adaptivePause = Math.max(0, pauseMs, this.hostHealth.getRecommendedPauseMs(host));
        this.recordHostPacing(host, afterSleep + adaptivePause);
      }
      return { ok: true };
    });
  }

  private isNodeCooledDownForHost(host: string | null, att: AgentAttachment, now: number): boolean {
    if (!host) return false;
    if (this.cooldowns.isCooledDown(host, att.siteId, now)) return true;
    if (att.publicIp && this.cooldowns.isCooledDown(host, `ip:${att.publicIp}`, now)) return true;
    return false;
  }

  private record429CooldownForNode(host: string, att: AgentAttachment, expiresAt: number): void {
    this.cooldowns.setCooldown(host, att.siteId, expiresAt);
    if (att.publicIp) {
      this.cooldowns.setCooldown(host, `ip:${att.publicIp}`, expiresAt);
    }
  }

  /**
   * Picks an eligible node for `host`:
   *  1. Honors existing 30m sticky `host -> siteId` affinity so one origin never rotates IPs across sequential calls.
   *  2. For unpinned hosts, groups eligible nodes by `publicIp` (falling back to `siteId` when IP is unknown), picks
   *     the Least-Recently-Used `publicIp` egress group first, and picks the LRU node within that group.
   *  Nodes that can start `job` right away go first, and among those the least loaded relative to its capacity.
   */
  private chooseCandidateForHost(
    host: string | null,
    job: FetchRequestShape | undefined,
    eligibleIn: Array<{ ws: HubSocketLike; att: AgentAttachment }>,
    virtualLastJobAt: Map<string, number>,
    now: number,
    wantSite?: string,
  ): { ws: HubSocketLike; att: AgentAttachment } {
    let eligible = eligibleIn;
    let pinnedBusy = false;
    const startsNow = (c: { att: AgentAttachment }) => this.wouldStart(c.att, nodeJobOf([job], c.att));
    if (!wantSite && host) {
      const stickySite = this.getStickySite(host, now);
      if (stickySite) {
        const match = eligible.find((c) => c.att.siteId === stickySite);
        if (match) {
          this.setStickyHost(host, match.att.siteId, now);
          // The pinned node keeps the host unless the job has to wait there and another eligible node can start it
          // now, or has a shorter job queue when none can: then this call overflows to that node (bounded by
          // maxHostConcurrency) while the pin stays on the original node. Ties keep the pinned node.
          if (startsNow(match)) return match;
          if (!eligible.some(startsNow) && this.nodeLoad(match.att) <= Math.min(...eligible.map((c) => this.nodeLoad(c.att)))) {
            return match;
          }
          pinnedBusy = true;
        }
      }
    }
    const free = eligible.filter(startsNow);
    if (free.length > 0) eligible = free;
    if (eligible.length > 1) {
      // Spread jobs by free capacity; when every node is full, queue behind the shortest job queue.
      const minLoad = Math.min(...eligible.map((c) => this.nodeLoad(c.att)));
      eligible = eligible.filter((c) => this.nodeLoad(c.att) === minLoad);
    }

    let chosen = eligible[0]!;
    if (eligible.length > 1) {
      const stats: Record<string, Array<{ lastJobAt: number }>> = {};
      for (const { att } of eligible) {
        const v = virtualLastJobAt.get(att.siteId) ?? 0;
        const s = this.siteStats.getStats(att.siteId);
        if (v > 0 || s) stats[att.siteId] = [...(v > 0 ? [{ lastJobAt: v }] : []), ...(s ? [s] : [])];
      }
      const winId = runFleetPlan({
        candidates: eligible.map(({ att }) => ({ siteId: att.siteId, publicIp: att.publicIp, lastJobAt: att.lastJobAt, connectedAt: att.connectedAt })),
        stats,
      }).order?.[0];
      if (winId) chosen = eligible.find((c) => c.att.siteId === winId) ?? chosen;
    }

    if (!wantSite && host && !pinnedBusy) {
      this.setStickyHost(host, chosen.att.siteId, now);
    }
    return chosen;
  }

  /** Attaches metadata onto a newly accepted HAOS site WebSocket, retiring any stale duplicate socket for that siteId. */
  registerAgent(
    ws: HubSocketLike,
    siteId: string,
    arch?: string | null,
    meta?: {
      version?: string | null;
      goVersion?: string | null;
      browserVersion?: string | null;
      browserSandbox?: string | boolean | null;
      publicIp?: string | null;
      capabilities?: string | string[] | null;
      maxJobs?: string | number | null;
    },
  ): AgentAttachment {
    const normalized = siteId.trim().toLowerCase();
    let prev = this.siteStats.getStats(normalized);
    const oldNonZero: SiteStatsRecord[] = [];
    for (const old of this.getSockets(`site:${normalized}`)) {
      if (old === ws) continue;
      const oldRaw = old.deserializeAttachment() as Partial<AgentAttachment> | null;
      if (oldRaw && ((oldRaw.lastJobAt ?? 0) > 0 || (oldRaw.jobsOk ?? 0) > 0 || (oldRaw.jobsErr ?? 0) > 0)) {
        oldNonZero.push({ siteId: normalized, lastJobAt: oldRaw.lastJobAt ?? 0, jobsOk: oldRaw.jobsOk ?? 0, jobsErr: oldRaw.jobsErr ?? 0 });
      }
      this.abortJobsForSocket(old, `site ${normalized} reconnected`);
      retireSocket(old, 'replaced');
    }
    if (oldNonZero.length > 0) {
      prev = runFleetPlan({ statsList: [...(prev ? [prev] : []), ...oldNonZero] }).foldedStats ?? prev;
      if (prev) this.siteStats.setStats({ ...prev, siteId: normalized });
    }
    const version = sanitizeVersion(meta?.version);
    const goVersion = sanitizeGoVersion(meta?.goVersion);
    const browserVersion = sanitizeBrowserVersion(meta?.browserVersion);
    const browserSandbox = sanitizeBrowserSandbox(meta?.browserSandbox);
    const publicIp = sanitizePublicIp(meta?.publicIp);
    const capabilities = sanitizeCapabilities(meta?.capabilities);
    const maxJobs = sanitizeMaxJobs(meta?.maxJobs);
    const att: AgentAttachment = {
      siteId: normalized,
      arch: sanitizeArch(arch),
      ...(version ? { version } : {}),
      ...(goVersion ? { goVersion } : {}),
      ...(browserVersion ? { browserVersion } : {}),
      ...(browserSandbox ? { browserSandbox } : {}),
      ...(publicIp ? { publicIp } : {}),
      ...(capabilities ? { capabilities } : {}),
      ...(maxJobs ? { maxJobs } : {}),
      connectedAt: this.now(),
      lastJobAt: prev?.lastJobAt ?? 0,
      jobsOk: prev?.jobsOk ?? 0,
      jobsErr: prev?.jobsErr ?? 0,
    };
    ws.serializeAttachment(att);
    return att;
  }

  /** Updates version / goVersion / browserVersion / browserSandbox / arch / capabilities metadata on an active socket when `agent_hello` arrives. */
  updateAgentHello(
    ws: HubSocketLike,
    hello: {
      version?: string | null;
      goVersion?: string | null;
      browserVersion?: string | null;
      browserSandbox?: string | boolean | null;
      trackerListVersion?: string | null;
      arch?: string | null;
      capabilities?: string[] | null;
      maxJobs?: number | null;
    },
  ): AgentAttachment | null {
    const raw = ws.deserializeAttachment();
    if (!isAttachment(raw)) return null;
    const version = sanitizeVersion(hello.version) ?? raw.version;
    const goVersion = sanitizeGoVersion(hello.goVersion) ?? raw.goVersion;
    const browserVersion = sanitizeBrowserVersion(hello.browserVersion) ?? raw.browserVersion;
    const browserSandbox = sanitizeBrowserSandbox(hello.browserSandbox) ?? raw.browserSandbox;
    const trackerListVersion = sanitizeVersion(hello.trackerListVersion) ?? raw.trackerListVersion;
    const arch = hello.arch ? sanitizeArch(hello.arch) : raw.arch;
    const capabilities = sanitizeCapabilities(hello.capabilities) ?? raw.capabilities;
    const maxJobs = sanitizeMaxJobs(hello.maxJobs) ?? raw.maxJobs;
    const updated: AgentAttachment = {
      ...raw,
      arch,
      ...(version ? { version } : {}),
      ...(goVersion ? { goVersion } : {}),
      ...(browserVersion ? { browserVersion } : {}),
      ...(browserSandbox ? { browserSandbox } : {}),
      ...(trackerListVersion ? { trackerListVersion } : {}),
      ...(capabilities ? { capabilities } : {}),
      ...(maxJobs ? { maxJobs } : {}),
    };
    ws.serializeAttachment(updated);
    return updated;
  }

  /** Records an agent's confirmation (`tracker_list_ack`) that it loaded a specific EasyPrivacy tracker list version. */
  noteTrackerListAck(ws: HubSocketLike, version?: string | null): AgentAttachment | null {
    const raw = ws.deserializeAttachment();
    if (!isAttachment(raw)) return null;
    const cleanVer = sanitizeVersion(version);
    if (!cleanVer) return raw;
    const updated: AgentAttachment = {
      ...raw,
      trackerListVersion: cleanVer,
    };
    ws.serializeAttachment(updated);
    return updated;
  }

  /** Sends the currently active tracker list frames (if any) to a newly connected or reconnected agent socket. */
  sendCurrentTrackerListToSocket(ws: HubSocketLike): void {
    if (!this.activeTrackerListVersion || this.activeTrackerListFrames.length === 0) return;
    if (!isOpenSocket(ws)) return;
    for (const frame of this.activeTrackerListFrames) {
      try {
        ws.send(frame);
      } catch {
        break;
      }
    }
  }

  /**
   * Updates the active tracker list held by the Hub coordinator and broadcasts it to all connected agent sockets
   * whenever the version changes.
   */
  setTrackerListBroadcast(version: string | null, frames: string[]): void {
    const cleanVer = version ? sanitizeVersion(version) ?? null : null;
    if (!cleanVer || frames.length === 0) {
      this.activeTrackerListVersion = null;
      this.activeTrackerListFrames = [];
      return;
    }
    const changed = this.activeTrackerListVersion !== cleanVer;
    this.activeTrackerListVersion = cleanVer;
    this.activeTrackerListFrames = [...frames];
    if (changed) {
      for (const ws of this.getSockets()) {
        if (!isOpenSocket(ws)) continue;
        const att = ws.deserializeAttachment();
        if (isAttachment(att) && att.trackerListVersion === cleanVer) continue;
        for (const frame of this.activeTrackerListFrames) {
          try {
            ws.send(frame);
          } catch {
            break;
          }
        }
      }
    }
  }

  getTrackerListVersion(): string | null {
    return this.activeTrackerListVersion;
  }

  /** Called from `webSocketClose` / `webSocketError` so in-flight jobs fail over immediately to another HAOS site. */
  handleDisconnect(ws: HubSocketLike, reason = 'socket_closed'): void {
    const raw = ws.deserializeAttachment();
    this.abortJobsForSocket(ws, reason);
    if (isAttachment(raw)) {
      const stillConnected = this.getSockets(`site:${raw.siteId}`).some(
        (s) => s !== ws && isOpenSocket(s) && isAttachment(s.deserializeAttachment()),
      );
      if (!stillConnected) {
        this.cooldowns.clearSite(raw.siteId);
        this.affinities.clearSite(raw.siteId);
      }
    }
  }

  /** Closes every live socket of one site (its token was revoked or rotated) and fails its in-flight jobs. */
  retireSite(siteId: string, reason: string): number {
    const normalized = siteId.trim().toLowerCase();
    let closed = 0;
    for (const ws of this.getSockets(`site:${normalized}`)) {
      this.abortJobsForSocket(ws, reason);
      retireSocket(ws, reason);
      closed++;
    }
    return closed;
  }

  private abortJobsForSocket(ws: HubSocketLike, reason: string): void {
    for (const [id, job] of this.pending.entries()) {
      if (job.ws === ws) {
        clearTimeout(job.timer);
        this.pending.delete(id);
        job.reject(new Error(reason));
      }
    }
  }

  private activeSocketsBySite(): Array<{ ws: HubSocketLike; att: AgentAttachment }> {
    const bySite = new Map<string, { ws: HubSocketLike; att: AgentAttachment }>();
    for (const ws of this.getSockets()) {
      if (!isOpenSocket(ws)) continue;
      const raw = ws.deserializeAttachment();
      if (!isAttachment(raw)) continue;
      const stored = !raw.lastJobAt && !raw.jobsOk && !raw.jobsErr ? this.siteStats.getStats(raw.siteId) : null;
      const att: AgentAttachment = stored
        ? { ...raw, lastJobAt: stored.lastJobAt, jobsOk: stored.jobsOk, jobsErr: stored.jobsErr }
        : { ...raw };
      const prev = bySite.get(raw.siteId);
      if (!prev) {
        bySite.set(raw.siteId, { ws, att });
      } else if (raw.connectedAt >= prev.att.connectedAt) {
        this.abortJobsForSocket(prev.ws, `site ${raw.siteId} superseded`);
        retireSocket(prev.ws, 'replaced');
        bySite.set(raw.siteId, { ws, att });
      } else {
        this.abortJobsForSocket(ws, `site ${raw.siteId} superseded`);
        retireSocket(ws, 'replaced');
      }
    }
    return [...bySite.values()];
  }

  /**
   * Node processing (NODE_PROCESSING=on): sends one whole hub API request to a connected node, which answers it with
   * the Go hub built into every node since v2.8.37 (`internal/agent/relay.go`), and waits for the reply the node posts
   * to `/agent/relay-reply`. Returns null when no node can take it, so the caller can process on the hub instead.
   * Delegates candidate ordering to Go `internal/fleet` (`fleet_plan` WASM op) and records Fleet job counters.
   */
  async relayToNode(envelope: RelayRequestBody, opts: { timeoutMs?: number } = {}): Promise<NodeRelayResult | null> {
    const eligible = this.activeSocketsBySite().filter(({ att }) => !att.replaced && nodeSupportsRelay(att.version));
    if (eligible.length === 0) return null;
    const bySite = new Map(eligible.map((e) => [e.att.siteId, e]));
    const busy = new Set<string>();
    for (const p of this.pendingRelays.values()) busy.add(p.siteId);
    for (const { att } of eligible) if (this.isSiteBusy(att.siteId)) busy.add(att.siteId);
    const stats: Record<string, SiteStatsRecord[]> = {};
    for (const { att } of eligible) {
      const s = this.siteStats.getStats(att.siteId);
      if (s) stats[att.siteId] = [s];
    }
    const order =
      eligible.length === 1
        ? [eligible[0]!.att.siteId]
        : (runFleetPlan({
            candidates: eligible.map(({ att }) => ({ siteId: att.siteId, publicIp: att.publicIp, lastJobAt: att.lastJobAt, connectedAt: att.connectedAt })),
            busy: [...busy],
            stats,
          }).order ?? eligible.map((e) => e.att.siteId));

    for (let attempt = 0; attempt < order.length; attempt++) {
      const { ws, att } = bySite.get(order[attempt]!)!;
      const reply = await this.sendRelay(ws, att.siteId, envelope, opts.timeoutMs ?? NODE_RELAY_TIMEOUT_MS);
      const errCode = relayReplyError(reply);
      if (reply.status === 503 && errCode === 'relay_node_busy' && attempt + 1 < order.length) continue;
      if (errCode === 'relay_node_unreachable' || errCode === 'relay_timeout') {
        this.recordSocketJob(ws, att, 'err');
        if (errCode === 'relay_node_unreachable' && attempt + 1 < order.length) continue;
        return { siteId: att.siteId, reply };
      }
      this.recordSocketJob(ws, att, 'ok');
      return { siteId: att.siteId, reply };
    }
    return null;
  }

  private sendRelay(ws: HubSocketLike, siteId: string, envelope: RelayRequestBody, timeoutMs: number): Promise<RelayReplyBody> {
    const jobId = `rly_${this.uuid().replace(/-/g, '')}`;
    const nonce = this.uuid().replace(/-/g, '');
    return new Promise<RelayReplyBody>((resolve) => {
      const timer = setTimeout(() => {
        this.pendingRelays.delete(jobId);
        resolve(relayErrorReply(504, 'relay_timeout'));
      }, timeoutMs);
      this.pendingRelays.set(jobId, {
        nonce,
        siteId,
        resolve: (r) => {
          clearTimeout(timer);
          this.pendingRelays.delete(jobId);
          resolve(r);
        },
      });
      try {
        ws.send(JSON.stringify({ type: 'relay', jobId, jobNonce: nonce, relay: envelope }));
      } catch {
        this.pendingRelays.get(jobId)?.resolve(relayErrorReply(502, 'relay_node_unreachable'));
      }
    });
  }

  /** True when this hub instance is waiting for this relay reply from this node (checked before reading the body). */
  hasPendingRelay(jobId: string, nonce: string, siteId: string): boolean {
    const p = this.pendingRelays.get(jobId);
    return Boolean(p && p.siteId === siteId && sameBytes(p.nonce, nonce));
  }

  /** Delivers a node's relay reply; only the node the job was sent to, with the job's nonce, can complete it. */
  deliverRelayReply(jobId: string, nonce: string, siteId: string, reply: RelayReplyBody): boolean {
    if (!this.hasPendingRelay(jobId, nonce, siteId)) return false;
    this.pendingRelays.get(jobId)!.resolve(reply);
    return true;
  }

  /** Lists all currently connected HAOS remote agents and their health, version, and publicIp metadata. */
  listAgents(): {
    connected: number;
    distinctPublicIps: number;
    trackerListVersion: string | null;
    agents: AgentAttachment[];
  } {
    const agents = this.activeSocketsBySite()
      .map(({ att }) => ({ ...att }))
      .sort((a, b) => a.siteId.localeCompare(b.siteId));
    const distinctIps = new Set(agents.map((a) => a.publicIp ?? `site:${a.siteId}`)).size;
    return {
      connected: agents.length,
      distinctPublicIps: distinctIps,
      trackerListVersion: this.activeTrackerListVersion,
      agents,
    };
  }

  listAffinities(): AffinityPin[] {
    return this.cooldowns.listPins(this.now());
  }

  clearAffinities(siteId?: string): void {
    const clean = siteId?.trim().toLowerCase();
    if (clean) {
      this.cooldowns.clearSite(clean);
      this.affinities.clearSite(clean);
    } else {
      this.cooldowns.clearAll();
      this.hostWindows.clearAll();
      this.affinities.clearAll();
      this.hostHealth.clearAll();
    }
  }

  listHostHealth(limit = 100): HostHealthRecord[] {
    return this.hostHealth.listHosts(limit);
  }

  recordHostOutcome(params: {
    host: string;
    status: number;
    outcome: string;
    ttfbMs?: number;
    retryAfterMs?: number;
    wafVendor?: string;
    now?: number;
  }): void {
    this.hostHealth.recordOutcome({ ...params, now: params.now ?? this.now() });
  }

  async dispatchFetch(
    rawCallBody: string,
    trace: Record<string, string> = {},
    opts: {
      preferredSite?: string;
      timeoutMs?: number;
      artifactPolicy?: ArtifactDispatchPolicy;
      robotsBypassHosts?: string[];
    } = {},
  ): Promise<AgentDispatchResult> {
    if (utf8Encoder.encode(rawCallBody).byteLength > MAX_CALL_UTF8_BYTES) {
      return {
        ok: false,
        status: 413,
        error: 'call_too_large',
        message: `call body exceeds ${MAX_CALL_UTF8_BYTES} UTF-8 bytes`,
      };
    }

    let call: { requests?: Array<{ url?: unknown; [k: string]: unknown }>; options?: unknown; maxSeconds?: number };
    try {
      call = JSON.parse(rawCallBody) as {
        requests?: Array<{ url?: unknown; [k: string]: unknown }>;
        options?: unknown;
        maxSeconds?: number;
      };
    } catch {
      return { ok: false, status: 400, error: 'bad_json', message: 'invalid JSON body' };
    }
    if (!Array.isArray(call?.requests) || call.requests.length === 0) {
      return { ok: false, status: 400, error: 'bad_requests', message: 'requests must be a non-empty array' };
    }

    const total = call.requests.length;
    const maxSeconds = call.maxSeconds && call.maxSeconds > 0 ? call.maxSeconds : 60;
    const defaultTimeout = Math.min(MAX_JOB_TIMEOUT_MS, Math.max(MIN_JOB_TIMEOUT_MS, (maxSeconds + 5) * 1_000));
    const timeoutMs = opts.timeoutMs ?? defaultTimeout;
    const wantSite = opts.preferredSite?.trim().toLowerCase();

    const requiresBrowser = call.requests.some(
      (r) =>
        r?.kind === 'render' ||
        (typeof r?.renderMode === 'string' && r.renderMode.toLowerCase() === 'always') ||
        r?.interact !== undefined,
    );
    const prefersFat =
      requiresBrowser ||
      call.requests.some(
        (r) =>
          r?.kind === 'pdf' ||
          (typeof r?.renderMode === 'string' && r.renderMode.toLowerCase() === 'auto'),
      );

    const initialActiveAll = this.activeSocketsBySite().filter((e) => !wantSite || e.att.siteId === wantSite);
    const initialActive = requiresBrowser
      ? initialActiveAll.filter((e) => e.att.capabilities?.includes('browser-v1'))
      : initialActiveAll;
    if (initialActive.length === 0) {
      if (requiresBrowser) {
        return {
          ok: false,
          status: 503,
          error: 'browser_worker_required',
          message: wantSite
            ? `Worker node '${wantSite}' is offline or does not have browser rendering enabled (enable allow_no_sandbox_browser in the Home Assistant add-on configuration, or connect a worker with Chromium enabled).`
            : 'Browser rendering is not enabled on any connected worker node. Enable allow_no_sandbox_browser in the Home Assistant add-on configuration, or connect a worker with Chromium enabled.',
        };
      }
      const msg = wantSite
        ? `Worker node '${wantSite}' is not connected`
        : 'No remote worker nodes are currently connected';
      return { ok: false, status: 503, error: 'no_agents', message: msg };
    }

    const rawPauseMs =
      call.options && typeof call.options === 'object' && typeof (call.options as { pauseMs?: unknown }).pauseMs === 'number'
        ? Math.min(30_000, Math.max(0, Math.floor((call.options as { pauseMs: number }).pauseMs)))
        : DEFAULT_CROSS_NODE_PAUSE_MS;
    const crossNodePauseMs = rawPauseMs > 0 ? rawPauseMs : DEFAULT_CROSS_NODE_PAUSE_MS;

    const allCallHosts = [...new Set(call.requests.map((r) => extractPrimaryHost(r?.url)).filter((h): h is string => Boolean(h)))];
    const callStartedAt = this.now();
    const budgetDeadlineAt = callStartedAt + maxSeconds * 1_000;
    const hostQueueDeadlineAt = opts.timeoutMs !== undefined ? callStartedAt + opts.timeoutMs : budgetDeadlineAt;

    // Serialize concurrent calls touching any of the same origin hosts in strict FIFO order with bounded queue depth & pre-queue deadline (H5).
    try {
      return await this.withHostSlots(allCallHosts, async () => {
        const startedAt = callStartedAt;
        let hostWaitMs = Math.max(0, this.now() - callStartedAt);
        let nodeWaitMs = 0;
        const finalResults: Array<CrawlResultItem | undefined> = Array.from({ length: total }, () => undefined);
      const triedSites = Array.from({ length: total }, () => new Set<string>());
      const triedIps = Array.from({ length: total }, () => new Set<string>());
      const sitesUsed: string[] = [];
      let pendingIndices = Array.from({ length: total }, (_, i) => i);
      let lastError = 'dispatch failed';
      let permanentFailure: PermanentJobError | null = null;
      let lastRawSingleBody: string | null = null;
      let retryAfterBudgetExceeded = false;
      let maxBlockedWaitMs = 0;
      let round = 0;

      while (pendingIndices.length > 0 && round < 4 && !permanentFailure) {
        round++;
        const roundLookupNow = this.now();
        const activeCandidatesAll = this.activeSocketsBySite().filter((e) => !wantSite || e.att.siteId === wantSite);
        const activeCandidates = requiresBrowser
          ? activeCandidatesAll.filter((e) => e.att.capabilities?.includes('browser-v1'))
          : activeCandidatesAll;
        if (activeCandidates.length === 0) break;

        const bySiteBatch = new Map<
          string,
          { candidate: { ws: HubSocketLike; att: AgentAttachment }; reqIndices: number[]; job: NodeJob }
        >();
        const chosenByHost = new Map<string, { ws: HubSocketLike; att: AgentAttachment }>();
        const virtualLastJobAt = new Map<string, number>();
        const virtualBase =
          pendingIndices.length > 1
            ? (runFleetPlan({
                statsList: activeCandidates.map((c) => ({ lastJobAt: c.att.lastJobAt })),
                now: roundLookupNow,
                lastStamp: this.lastIssuedJobStamp,
              }).nextStamp ?? roundLookupNow)
            : roundLookupNow;
        let virtualTick = 0;

        for (const reqIdx of pendingIndices) {
          const host = extractPrimaryHost(call.requests![reqIdx]?.url);
          const eligibleAll = activeCandidates.filter((c) => {
            if (triedSites[reqIdx]!.has(c.att.siteId)) return false;
            if (c.att.publicIp && triedIps[reqIdx]!.has(c.att.publicIp)) return false;
            if (!wantSite && this.isNodeCooledDownForHost(host, c.att, roundLookupNow)) return false;
            return true;
          });
          if (eligibleAll.length === 0) continue;
          const fatSubset = prefersFat
            ? eligibleAll.filter((c) => c.att.capabilities?.includes('browser-v1') || c.att.capabilities?.includes('pdf-v1'))
            : [];
          const baseEligible = fatSubset.length > 0 ? fatSubset : eligibleAll;
          // A node without `site-doc-v1` cannot finish a feed over the byte cap, so use one that can while the fleet is mixed.
          const siteDocSubset = call.requests![reqIdx]?.siteDoc
            ? baseEligible.filter((c) => c.att.capabilities?.includes('site-doc-v1'))
            : [];
          const eligible = siteDocSubset.length > 0 ? siteDocSubset : baseEligible;

          let chosen = host ? chosenByHost.get(host) : undefined;
          if (!chosen || !eligible.some((c) => c.att.siteId === chosen!.att.siteId)) {
            chosen = this.chooseCandidateForHost(host, call.requests![reqIdx], eligible, virtualLastJobAt, roundLookupNow, wantSite);
            virtualTick++;
            virtualLastJobAt.set(chosen.att.siteId, virtualBase + virtualTick);
            if (host) chosenByHost.set(host, chosen);
          }

          let bucket = bySiteBatch.get(chosen.att.siteId);
          if (!bucket) {
            bucket = { candidate: chosen, reqIndices: [], job: { keys: [], mayRender: false } };
            bySiteBatch.set(chosen.att.siteId, bucket);
          }
          bucket.reqIndices.push(reqIdx);
        }

        if (bySiteBatch.size === 0) {
          if (finalResults.every((r) => r === undefined) && triedSites.every((s) => s.size === 0)) {
            // Check whether an origin's Retry-After window exceeds the caller's maxSeconds budget.
            const nowCheck = this.now();
            const maxHostWait = Math.max(0, ...allCallHosts.map((h) => this.getHostNextAllowed(h, nowCheck) - nowCheck));
            const retryAfterSec = maxHostWait > 0 ? Math.max(1, Math.ceil(maxHostWait / 1_000)) : undefined;
            return {
              ok: false,
              status: 429,
              error: 'all_agents_rate_limited',
              message: 'all connected remote sites are currently in 429 cooldown for this host',
              retryAfterBudgetExceeded: nowCheck + maxHostWait > budgetDeadlineAt,
              ...(retryAfterSec !== undefined ? { retryAfterSec } : {}),
            };
          }
          break;
        }

        // Claim the chosen nodes synchronously so overlapping calls see them busy and overflow to free nodes.
        for (const [siteId, bucket] of bySiteBatch) {
          bucket.job = nodeJobOf(bucket.reqIndices.map((idx) => call.requests![idx]), bucket.candidate.att);
          this.claimNode(siteId, bucket.job);
        }

        // Pacing runs per bucket AFTER its node slot is acquired (below): a call queued behind a busy node never holds
        // the per-host pacing mutex, so other calls to the same host on free nodes are not blocked behind it. Inside
        // the short FIFO mutex the bucket waits out pauseMs / Retry-After, sends its frame, and stamps the next allowed
        // start from that send, so dispatch starts to one host stay at least pauseMs apart.
        const hostsBySite = new Map<string, string[]>();
        for (const [host, cand] of chosenByHost) {
          const list = hostsBySite.get(cand.att.siteId) ?? [];
          list.push(host);
          hostsBySite.set(cand.att.siteId, list);
        }
        let pacingBudgetExceeded = false;
        let roundPaceWaitMs = 0;
        // An unexpected (non-PermanentJobError) failure of the hub's own pacing lock is a hub fault, not a node fault:
        // it skips node-failure accounting and is rethrown after the round so the caller gets 503 hub_unavailable.
        let hubLockError: unknown;

        const nextPending: number[] = [];

        await Promise.all(
          [...bySiteBatch.values()].map(async ({ candidate, reqIndices, job: nodeJob }) => {
            const { ws, att } = candidate;
            for (const idx of reqIndices) {
              triedSites[idx]!.add(att.siteId);
            }

            const jobId = this.uuid();
            const jobNonce = this.uuid();
            const bucketHosts = hostsBySite.get(att.siteId) ?? [];

            const startJob = () => {
              const sendNow = this.now();
              const currentAtt = this.recordSocketJob(ws, att, 'start', sendNow + sitesUsed.length);

              const remainingBudgetMs = Math.max(1_000, budgetDeadlineAt - sendNow);
              const remainingSecs = Math.max(1, Math.min(maxSeconds, Math.ceil(remainingBudgetMs / 1_000)));
              const subRequests =
                reqIndices.length === total && round === 1
                  ? call.requests!
                  : reqIndices.map((idx) => call.requests![idx]!);
              const subCall = {
                ...call,
                maxSeconds: remainingSecs,
                requests: subRequests,
              };
              const remainingTimeoutMs =
                opts.timeoutMs ??
                Math.max(MIN_JOB_TIMEOUT_MS, Math.min(MAX_JOB_TIMEOUT_MS, remainingSecs * 1_000 + 10_000));

              const agentSupportsArtifacts = Boolean(currentAtt.capabilities?.includes('artifacts-v1'));
              const agentSupportsSets = Boolean(currentAtt.capabilities?.includes('artifact-sets-v1'));
              let effectiveArtifactPolicy = agentSupportsArtifacts ? opts.artifactPolicy : undefined;
              if (effectiveArtifactPolicy?.sets && !agentSupportsSets) {
                const { sets: _sets, setUserId: _setUserId, ...plain } = effectiveArtifactPolicy;
                effectiveArtifactPolicy = plain.mode === 'r2' ? plain : undefined;
              }
              const reqIds = new Set(
                subRequests
                  .map((r) => (typeof (r as { id?: unknown })?.id === 'string' ? (r as { id: string }).id : ''))
                  .filter(Boolean),
              );

              const jobPromise = this.sendAndAwaitJob(
                ws,
                att.siteId,
                jobId,
                jobNonce,
                subCall,
                trace,
                remainingTimeoutMs,
                reqIds,
                effectiveArtifactPolicy,
                opts.robotsBypassHosts,
              );
              return jobPromise;
            };

            let bucketPaceWaitMs = 0;
            let bucketNodeWaitMs = 0;

            try {
              let jobResult: Awaited<ReturnType<typeof startJob>> | null = null;
              for (let attempt = 0; ; attempt++) {
                // 1. Wait until the chosen node can take this job WITHOUT holding the per-host pacing mutex, so a
                //    call stuck behind a busy node never blocks other calls to the same host on free nodes.
                const idleRequestedAt = this.now();
                if (this.mustWaitForNode(att, nodeJob)) {
                  await this.withNodeSlot(att, nodeJob, async () => undefined, hostQueueDeadlineAt);
                }
                bucketNodeWaitMs += Math.max(0, this.now() - idleRequestedAt);

                // 2. Inside the short FIFO pacing mutex: wait out pauseMs / Retry-After, then (node still free) enter its
                //    slot and send before releasing the mutex, stamping the next allowed start from the send.
                const paceRequestedAt = this.now();
                const lastAttempt = attempt >= MAX_PACE_NODE_RETRIES;
                const gate = await this.withHostLocks(
                  bucketHosts,
                  async () => {
                    const preDispatchNow = this.now();
                    let maxWaitMs = 0;
                    for (const host of bucketHosts) {
                      const nextAt = this.getHostNextAllowed(host, preDispatchNow);
                      if (nextAt > preDispatchNow) maxWaitMs = Math.max(maxWaitMs, nextAt - preDispatchNow);
                    }
                    if (maxWaitMs > 0) {
                      if (preDispatchNow + maxWaitMs > budgetDeadlineAt) {
                        return { kind: 'budget' as const, maxWaitMs, at: preDispatchNow };
                      }
                      await this.sleep(maxWaitMs);
                    }
                    // Another job took the slot during the pause: give the turn back (unstamped) and wait again.
                    if (this.mustWaitForNode(att, nodeJob) && !lastAttempt) return { kind: 'retry' as const, at: this.now() };
                    let sentAt = this.now();
                    let markSent!: () => void;
                    const sent = new Promise<void>((resolve) => {
                      markSent = resolve;
                    });
                    const slotRequestedAt = this.now();
                    const job = this.withNodeSlot(
                      att,
                      nodeJob,
                      async () => {
                        bucketNodeWaitMs += Math.max(0, this.now() - slotRequestedAt);
                        const pending = startJob();
                        sentAt = this.now();
                        for (const host of bucketHosts) this.recordHostPacing(host, sentAt + crossNodePauseMs);
                        markSent();
                        return await pending;
                      },
                      hostQueueDeadlineAt,
                    );
                    await Promise.race([sent, job.then(() => undefined, () => undefined)]);
                    return { kind: 'sent' as const, job, at: sentAt };
                  },
                  hostQueueDeadlineAt,
                ).catch((e: unknown) => {
                  if (!(e instanceof PermanentJobError)) hubLockError ??= e;
                  throw e;
                });
                // Measured inside the mutex (decision / send time), not after it returns, so a later holder's pause
                // never counts as this call's wait.
                bucketPaceWaitMs += Math.max(0, gate.at - paceRequestedAt);
                if (gate.kind === 'budget') {
                  pacingBudgetExceeded = true;
                  maxBlockedWaitMs = Math.max(maxBlockedWaitMs, gate.maxWaitMs);
                  break;
                }
                if (gate.kind === 'retry') continue;
                jobResult = await gate.job;
                break;
              }
              nodeWaitMs = Math.max(nodeWaitMs, bucketNodeWaitMs);
              roundPaceWaitMs = Math.max(roundPaceWaitMs, bucketPaceWaitMs);
              if (jobResult === null) return; // this host's pause / Retry-After window outlasts the call budget

              const { bodyText, authorizedBlobs, sets } = jobResult;
              this.recordSocketJob(ws, att, 'ok');
              sitesUsed.push(att.siteId);

              let parsed: CrawlReplyShape;
              try {
                parsed = JSON.parse(bodyText) as CrawlReplyShape;
              } catch {
                lastError = `invalid JSON reply from ${att.siteId}`;
                for (const idx of reqIndices) nextPending.push(idx);
                return;
              }

              if (!Array.isArray(parsed.results) || parsed.results.length !== reqIndices.length) {
                lastError = `mismatched result count from ${att.siteId}`;
                for (const idx of reqIndices) nextPending.push(idx);
                return;
              }

              const replyNow = this.now();
              for (let j = 0; j < reqIndices.length; j++) {
                const origIdx = reqIndices[j]!;
                const dispatchedReq = call.requests![origIdx];
                const rawItem = parsed.results[j]!;
                // H6: Force `id` and `url` to the exact dispatched request, validate node-supplied `finalUrl`, and strip unauthorized artifact hashes!
                const rawFinalUrl = rawItem.finalUrl;
                const validatedFinal =
                  typeof rawFinalUrl === 'string' && rawFinalUrl.trim()
                    ? validatePublicHttpsTargetUrl(rawFinalUrl, this.selfHost)
                    : null;
                const item: CrawlResultItem = {
                  ...rawItem,
                  ...(typeof dispatchedReq?.id === 'string' ? { id: dispatchedReq.id } : {}),
                  url: String(dispatchedReq?.url ?? ''),
                };
                if (validatedFinal?.ok) {
                  item.finalUrl = validatedFinal.normalized;
                } else {
                  delete item.finalUrl;
                }
                const sanitizeActionUrls = (rawList: unknown): unknown => {
                  if (!Array.isArray(rawList)) return rawList;
                  return rawList.map((entry) => {
                    if (!entry || typeof entry !== 'object' || Array.isArray(entry)) return entry;
                    const copy = { ...(entry as Record<string, unknown>) };
                    for (const urlField of ['beforeUrl', 'afterUrl'] as const) {
                      const rawFieldVal = copy[urlField];
                      if (rawFieldVal !== undefined) {
                        const fieldChk =
                          typeof rawFieldVal === 'string' && rawFieldVal.trim()
                            ? validatePublicHttpsTargetUrl(rawFieldVal, this.selfHost)
                            : null;
                        if (fieldChk?.ok) {
                          copy[urlField] = fieldChk.normalized;
                        } else {
                          delete copy[urlField];
                        }
                      }
                    }
                    return copy;
                  });
                };
                if (item.actionResults !== undefined) {
                  item.actionResults = sanitizeActionUrls(item.actionResults);
                }
                if (item.actions !== undefined) {
                  item.actions = sanitizeActionUrls(item.actions);
                }
                if (item.interact && typeof item.interact === 'object' && !Array.isArray(item.interact)) {
                  const interactObj = item.interact as Record<string, unknown>;
                  if (interactObj.actionResults !== undefined) {
                    item.interact = {
                      ...interactObj,
                      actionResults: sanitizeActionUrls(interactObj.actionResults),
                    };
                  }
                }
                const rawArt = item.artifact as { blobSha256?: unknown } | undefined;
                if (rawArt !== undefined) {
                  const bsha = typeof rawArt?.blobSha256 === 'string' ? rawArt.blobSha256.trim().toLowerCase() : '';
                  if (!bsha || !authorizedBlobs.has(bsha)) {
                    delete item.artifact;
                  }
                }
                if (item.artifactSet !== undefined) {
                  // Only a set this job stored, described by what the hub itself read from the index.
                  const recorded = sets.get(String((item.artifactSet as { id?: unknown } | null)?.id ?? ''));
                  if (recorded) {
                    const isPrivateSet = opts.artifactPolicy?.setUserId !== undefined;
                    item.artifactSet = isPrivateSet ? { ...recorded, visibility: 'private' } : recorded;
                  }
                  else delete item.artifactSet;
                }
                finalResults[origIdx] = item;
                const itemHost = extractPrimaryHost(dispatchedReq?.url);
                const exactRetryMsForHealth = parseExactRetryAfterMs(item.retryAfter, replyNow);
                const itemTiming = (item as { timing?: { ttfbMs?: unknown } }).timing;
                const itemWaf = (item as { waf?: { vendor?: unknown } }).waf;
                if (itemHost) {
                  this.hostHealth.recordOutcome({
                    host: itemHost,
                    status: typeof item.status === 'number' ? item.status : 0,
                    outcome: typeof item.outcome === 'string' ? item.outcome : 'error',
                    ...(typeof itemTiming?.ttfbMs === 'number' ? { ttfbMs: itemTiming.ttfbMs } : {}),
                    ...(exactRetryMsForHealth !== null ? { retryAfterMs: Math.min(MAX_COOLDOWN_MS, exactRetryMsForHealth) } : {}),
                    ...(typeof itemWaf?.vendor === 'string' ? { wafVendor: itemWaf.vendor } : {}),
                    now: replyNow,
                  });
                }
                const effectiveHostPause = Math.max(
                  crossNodePauseMs,
                  itemHost ? this.hostHealth.getRecommendedPauseMs(itemHost) : 0,
                );
                this.recordHostPacing(itemHost, replyNow + effectiveHostPause);

                if (item.status === 429 && !isChallengeWireItem(item as Record<string, unknown>)) {
                  if (att.publicIp) triedIps[origIdx]!.add(att.publicIp);
                  const exactRetryMs = parseExactRetryAfterMs(item.retryAfter, replyNow);
                  const rawRequiredWaitMs = exactRetryMs !== null ? exactRetryMs : DEFAULT_429_NO_HEADER_WAIT_MS;
                  // M7: Clamp shared host pacing to MAX_COOLDOWN_MS while still honoring budget checks on exactRetryMs!
                  const clampedPacingWaitMs = Math.min(MAX_COOLDOWN_MS, rawRequiredWaitMs);
                  const cooldownDurMs = Math.min(MAX_COOLDOWN_MS, rawRequiredWaitMs + DEFAULT_429_COOLDOWN_MS);

                  if (itemHost) {
                    this.record429CooldownForNode(itemHost, att, replyNow + cooldownDurMs);
                    this.affinities.deleteStickyHost(itemHost);
                    this.recordHostPacing(itemHost, replyNow + clampedPacingWaitMs);
                  }

                  // Only attempt failover if we can honestly wait out the full Retry-After / 15s window within budget!
                  if (!wantSite) {
                    if (replyNow + rawRequiredWaitMs <= budgetDeadlineAt) {
                      nextPending.push(origIdx);
                    } else {
                      retryAfterBudgetExceeded = true;
                    }
                  }
                } else if (
                  !item.status &&
                  item.outcome === 'error' &&
                  !/robots\.txt|interact action \d+|selector_not_found|\bselector\b[\s\S]{0,120}\bnot found\b|invalid_|validation|unsupported protocol|refusing connection to non-public ip/i.test(
                    String((item as { problem?: unknown }).problem ?? ''),
                  ) &&
                  !Boolean((call.requests![origIdx] as { interact?: { sessionId?: unknown } } | undefined)?.interact?.sessionId) &&
                  !isAdapterSourceTimeout(call.requests![origIdx], (item as { problem?: unknown }).problem)
                ) {
                  if (itemHost && this.affinities.getStickySite(itemHost, replyNow) === att.siteId) {
                    this.affinities.deleteStickyHost(itemHost);
                  }
                  if (!wantSite && replyNow + crossNodePauseMs <= budgetDeadlineAt) {
                    nextPending.push(origIdx);
                  }
                }
              }
              if (total === 1 && reqIndices.length === 1) {
                parsed.results = [finalResults[0]!];
                lastRawSingleBody = JSON.stringify(parsed);
              }
            } catch (e) {
              if (e instanceof PermanentJobError) {
                permanentFailure = e;
                lastError = e.message;
                return;
              }
              if (hubLockError !== undefined && e === hubLockError) return;
              lastError = e instanceof Error ? e.message : String(e);
              this.recordSocketJob(ws, att, 'err');
              for (const idx of reqIndices) {
                const h = extractPrimaryHost(call.requests![idx]?.url);
                if (h && this.affinities.getStickySite(h, this.now()) === att.siteId) {
                  this.affinities.deleteStickyHost(h);
                }
                nextPending.push(idx);
              }
            } finally {
              this.releaseNodeClaim(att.siteId, nodeJob);
            }
          }),
        );
        hostWaitMs += roundPaceWaitMs;
        if (hubLockError !== undefined) throw hubLockError;
        if (pacingBudgetExceeded) {
          retryAfterBudgetExceeded = true;
          break;
        }

        nextPending.sort((a, b) => a - b);
        pendingIndices = nextPending;
      }

      if (permanentFailure) {
        const pf = permanentFailure as PermanentJobError;
        return {
          ok: false,
          status: pf.status,
          error: pf.code,
          message: pf.message,
        };
      }

      if (finalResults.some((r) => r === undefined)) {
        if (retryAfterBudgetExceeded && maxBlockedWaitMs > 0) {
          const retryAfterSec = Math.max(1, Math.ceil(maxBlockedWaitMs / 1_000));
          return {
            ok: false,
            status: 429,
            error: 'rate_limited',
            message: `origin Retry-After requires waiting ${retryAfterSec}s (exceeds ${maxSeconds}s request budget)`,
            retryAfterBudgetExceeded: true,
            retryAfterSec,
          };
        }
        return {
          ok: false,
          status: 502,
          error: 'agent_failed',
          message: lastError,
          ...(retryAfterBudgetExceeded ? { retryAfterBudgetExceeded: true } : {}),
        };
      }

      const uniqueSites = [...new Set(sitesUsed)];
      const siteLabel = uniqueSites.join('+') || wantSite || 'agent';

      if (total === 1 && sitesUsed.length === 1 && lastRawSingleBody !== null) {
        return {
          ok: true,
          siteId: siteLabel,
          bodyText: lastRawSingleBody,
          queueWaitMs: { hostMs: hostWaitMs, nodeMs: nodeWaitMs },
          ...(retryAfterBudgetExceeded ? { retryAfterBudgetExceeded: true } : {}),
        };
      }

      const assembled = finalResults as CrawlResultItem[];
      const mergedReply: CrawlReplyShape = {
        results: assembled,
        summary: recomputeSummary(assembled),
        durationMs: Math.max(0, this.now() - startedAt),
      };
      return {
        ok: true,
        siteId: siteLabel,
        bodyText: JSON.stringify(mergedReply),
        queueWaitMs: { hostMs: hostWaitMs, nodeMs: nodeWaitMs },
        ...(retryAfterBudgetExceeded ? { retryAfterBudgetExceeded: true } : {}),
      };
      }, hostQueueDeadlineAt);
    } catch (e) {
      if (e instanceof PermanentJobError) {
        return {
          ok: false,
          status: e.status,
          error: e.code,
          message: e.message,
        };
      }
      return {
        ok: false,
        status: 503,
        error: 'hub_unavailable',
        message: e instanceof Error ? e.message : String(e),
      };
    }
  }

  private sendAndAwaitJob(
    ws: HubSocketLike,
    siteId: string,
    jobId: string,
    jobNonce: string,
    call: unknown,
    trace: Record<string, string>,
    timeoutMs: number,
    requestIds: Set<string> = new Set(),
    artifactPolicy?: ArtifactDispatchPolicy,
    robotsBypassHosts?: string[],
  ): Promise<JobReply> {
    const { setUserId: _setUserId, ...framePolicy } = artifactPolicy ?? {};
    const frameText = JSON.stringify({
      type: 'dispatch',
      jobId,
      jobNonce,
      trace,
      ...(artifactPolicy ? { artifacts: framePolicy } : {}),
      ...(robotsBypassHosts && robotsBypassHosts.length > 0 ? { robotsBypassHosts } : {}),
      call,
    });
    const frameBytes = utf8Encoder.encode(frameText).byteLength;
    if (frameBytes > MAX_WS_FRAME_BYTES) {
      return Promise.reject(
        new PermanentJobError(413, 'call_too_large', `serialized dispatch frame (${frameBytes} bytes) exceeds 1 MiB limit`),
      );
    }

    return new Promise<JobReply>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(jobId);
        reject(new Error(`agent ${siteId} timed out after ${timeoutMs}ms`));
      }, timeoutMs);

      this.pending.set(jobId, {
        jobId,
        jobNonce,
        siteId,
        ws,
        timer,
        requestIds,
        authorizedBlobs: new Set<string>(),
        setBlocks: new Map(),
        sets: new Map(),
        ...(artifactPolicy ? { artifactPolicy } : {}),
        uploadedObjects: 0,
        uploadedStoredBytes: 0,
        uploadedContentBytes: 0,
        resolve,
        reject,
      });

      try {
        ws.send(frameText);
      } catch (e) {
        clearTimeout(timer);
        this.pending.delete(jobId);
        reject(e instanceof Error ? e : new Error(String(e)));
      }
    });
  }

  hasPendingJob(jobId: string, siteId: string): boolean {
    const job = this.pending.get(jobId);
    return Boolean(job && job.siteId === siteId.trim().toLowerCase());
  }

  verifyPendingJob(jobId: string, jobNonce: string, siteId: string): boolean {
    const job = this.pending.get(jobId);
    if (!job) return false;
    return jobNonce.length > 0 && sameBytes(jobNonce, job.jobNonce) && job.siteId === siteId.trim().toLowerCase();
  }

  authorizeArtifactUpload(params: AuthorizeArtifactUploadParams): AuthorizeArtifactUploadResult {
    const job = this.pending.get(params.jobId);
    if (!job) return { ok: false, status: 404, error: 'unknown_or_expired_job' };
    const nonceOk = params.jobNonce.length > 0 && sameBytes(params.jobNonce, job.jobNonce);
    const siteOk = params.siteId.trim().toLowerCase() === job.siteId;
    if (!nonceOk || !siteOk) {
      return { ok: false, status: 403, error: 'invalid_job_credentials' };
    }
    if (!job.artifactPolicy || (params.setPart ? !job.artifactPolicy.sets : job.artifactPolicy.mode !== 'r2')) {
      return { ok: false, status: 400, error: 'artifacts_not_enabled_for_job' };
    }
    if (params.retention !== job.artifactPolicy.retention) {
      return { ok: false, status: 400, error: 'retention_mismatch' };
    }
    if (!params.requestId || !job.requestIds.has(params.requestId)) {
      return { ok: false, status: 400, error: 'unknown_request_id' };
    }
    if (params.contentBytes < 0 || params.contentBytes > job.artifactPolicy.maxContentBytes) {
      return { ok: false, status: 413, error: 'content_bytes_exceeds_limit' };
    }
    if (!params.confirmOnly) {
      if (
        job.uploadedObjects + 1 > MAX_JOB_ARTIFACT_OBJECTS ||
        job.uploadedStoredBytes + params.storedBytes > MAX_JOB_STORED_BYTES ||
        job.uploadedContentBytes + params.contentBytes > MAX_JOB_CONTENT_BYTES
      ) {
        return { ok: false, status: 413, error: 'job_artifact_quota_exceeded' };
      }
      job.uploadedObjects += 1;
      job.uploadedStoredBytes += params.storedBytes;
      job.uploadedContentBytes += params.contentBytes;
    }
    if (params.setPart) {
      // Set parts never count as artifacts of the reply. An index is accepted only when this job uploaded every block
      // it lists with that content, so a node cannot point a set at objects it has not shown.
      const { blobSha256: blob = '', setContent, setIndex } = params;
      if (setContent && blob) job.setBlocks.set(blob, setContent);
      if (setIndex) {
        if (!setIndex.blocks.every(([b, content]) => job.setBlocks.get(b) === content)) {
          return { ok: false, status: 422, error: 'artifact_set_block_missing' };
        }
        job.sets.set(setIndex.summary.id, setIndex.summary);
      }
      const { setUserId } = job.artifactPolicy;
      return { ok: true, ...(setUserId !== undefined ? { setUserId } : {}) };
    }
    if (typeof params.blobSha256 === 'string' && /^[0-9a-f]{64}$/i.test(params.blobSha256.trim())) {
      job.authorizedBlobs.add(params.blobSha256.trim().toLowerCase());
    }
    return { ok: true };
  }

  failJob(jobId: string, jobNonce: string, siteId: string, reason: string, permanent = true): CompleteJobResult {
    const job = this.pending.get(jobId);
    if (!job) return { ok: false, status: 404, error: 'unknown_or_expired_job' };
    const nonceOk = jobNonce.length > 0 && sameBytes(jobNonce, job.jobNonce);
    const siteOk = siteId.trim().toLowerCase() === job.siteId;
    if (!nonceOk || !siteOk) {
      return { ok: false, status: 403, error: 'invalid_job_credentials' };
    }
    clearTimeout(job.timer);
    this.pending.delete(jobId);
    if (permanent) {
      const status = reason === 'too_large' ? 413 : 502;
      job.reject(new PermanentJobError(status, reason, `agent ${job.siteId} reply failed permanently: ${reason}`));
    } else {
      job.reject(new Error(`agent ${job.siteId} reply failed: ${reason}`));
    }
    return { ok: true, status: 200 };
  }

  completeJob(jobId: string, jobNonce: string, siteId: string, bodyText: string): CompleteJobResult {
    const job = this.pending.get(jobId);
    if (!job) return { ok: false, status: 404, error: 'unknown_or_expired_job' };
    const nonceOk = jobNonce.length > 0 && sameBytes(jobNonce, job.jobNonce);
    const siteOk = siteId.trim().toLowerCase() === job.siteId;
    if (!nonceOk || !siteOk) {
      return { ok: false, status: 403, error: 'invalid_job_credentials' };
    }
    clearTimeout(job.timer);
    this.pending.delete(jobId);
    job.resolve({ bodyText, authorizedBlobs: new Set(job.authorizedBlobs), sets: job.sets });
    return { ok: true, status: 200 };
  }
}

/** `auto` picks any connected node; `agent` is the same and is kept for callers that pin a `site`. */
export type FetchTarget = 'auto' | 'agent';

/**
 * Normalizes a caller's `target`. `container` used to fetch from Cloudflare itself; the hub no longer requests any
 * site, so it is accepted as an alias of `auto` to keep existing callers working.
 */
export function normalizeFetchTarget(raw: unknown): FetchTarget {
  return raw === 'agent' ? 'agent' : 'auto';
}

export function parseFetchTarget(url: URL): { ok: true; target: FetchTarget; site?: string } | { ok: false; message: string } {
  const rawTarget = (url.searchParams.get('target') ?? 'auto').trim().toLowerCase();
  if (rawTarget !== 'auto' && rawTarget !== 'container' && rawTarget !== 'agent') {
    return { ok: false, message: `unsupported target '${rawTarget}' (expected auto or agent)` };
  }
  const rawSite = (url.searchParams.get('site') ?? '').trim().toLowerCase();
  if (rawSite && !SITE_ID_PATTERN.test(rawSite)) {
    return { ok: false, message: `invalid site '${rawSite}'` };
  }
  return { ok: true, target: normalizeFetchTarget(rawTarget), ...(rawSite ? { site: rawSite } : {}) };
}

/** Response header carrying `AgentDispatchResult.queueWaitMs` as `host=<ms>;node=<ms>`. */
export const QUEUE_WAIT_HEADER = 'x-crawler-queue-ms';

export function parseQueueWaitHeader(value: string | null): { hostMs: number; nodeMs: number } | undefined {
  const m = /^host=(\d{1,9});node=(\d{1,9})$/.exec((value ?? '').trim());
  return m ? { hostMs: Number(m[1]), nodeMs: Number(m[2]) } : undefined;
}

function jsonWithVia(bodyText: string, status: number, via: string, agentOut?: AgentDispatchResult): Response {
  const q = agentOut?.ok ? agentOut.queueWaitMs : undefined;
  return new Response(bodyText, {
    status,
    headers: {
      'content-type': 'application/json',
      'cache-control': 'no-store',
      'x-crawler-via': via,
      ...(q ? { [QUEUE_WAIT_HEADER]: `host=${Math.round(q.hostMs)};node=${Math.round(q.nodeMs)}` } : {}),
    },
  });
}

/**
 * Sends a fetch call to the connected nodes and returns the reply as a Response. The coordinator already retries other
 * nodes and waits out `Retry-After`; when no node can serve the call the caller gets that error. The hub itself never
 * requests the site.
 */
export async function routeFetchToNodes(params: {
  site?: string;
  body: string;
  trace: Record<string, string>;
  callAgent: (body: string, trace: Record<string, string>, site?: string) => Promise<AgentDispatchResult>;
}): Promise<Response> {
  const { site, body, trace, callAgent } = params;
  let out: AgentDispatchResult;
  try {
    out = await callAgent(body, trace, site);
  } catch (e) {
    return Response.json(
      { error: 'hub_unavailable', message: e instanceof Error ? e.message : 'coordinator reset during dispatch' },
      { status: 503, headers: { 'cache-control': 'no-store' } },
    );
  }
  if (!out.ok) {
    return Response.json(
      { error: out.error, message: out.message },
      {
        status: out.status,
        headers: {
          'cache-control': 'no-store',
          ...(out.status === 429 && out.retryAfterSec ? { 'retry-after': String(out.retryAfterSec) } : {}),
        },
      },
    );
  }
  return jsonWithVia(out.bodyText, 200, `agent:${out.siteId}`, out);
}

export async function readAgentReplyBody(
  request: Request,
  maxBytes = MAX_REPLY_BYTES,
): Promise<{ ok: true; text: string } | { ok: false; status: number; error: string }> {
  if (!request.body) return { ok: false, status: 400, error: 'empty_body' };
  const encoding = (request.headers.get('content-encoding') ?? '').trim().toLowerCase();
  let stream: ReadableStream<Uint8Array> = request.body;
  if (encoding === 'gzip') {
    stream = request.body.pipeThrough(new DecompressionStream('gzip') as unknown as TransformStream<Uint8Array, Uint8Array>);
  } else if (encoding !== '' && encoding !== 'identity') {
    return { ok: false, status: 415, error: 'unsupported_encoding' };
  }

  const reader = stream.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      if (value) {
        total += value.byteLength;
        if (total > maxBytes) {
          await reader.cancel('reply exceeded maxBytes').catch(() => undefined);
          return { ok: false, status: 413, error: 'too_large' };
        }
        chunks.push(value);
      }
    }
  } catch {
    return { ok: false, status: 400, error: 'invalid_compressed_body' };
  }

  const joined = new Uint8Array(total);
  let offset = 0;
  for (const c of chunks) {
    joined.set(c, offset);
    offset += c.byteLength;
  }
  return { ok: true, text: new TextDecoder().decode(joined) };
}
