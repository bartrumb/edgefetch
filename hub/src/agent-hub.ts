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
 *    At most `maxHostConcurrency` (default 5) calls touching one origin host hold a FIFO slot at once (`hostSlots`).
 *    Each slot holder then passes a short in-DO FIFO pacing mutex (`hostLocks`) that awaits and re-stamps
 *    `hostNextAllowed` (`pauseMs`, 1s default, or `Retry-After`) atomically, so dispatch starts to one host stay spaced
 *    and overlapping calls never sleep together and burst it. A pinned node that cannot start the job yet overflows the
 *    call to a node that can, without moving the pin.
 *  - Parallel Jobs Per Node:
 *    A node announces how many jobs it runs at once (`maxJobs`, 1 when it announces none, at most `MAX_NODE_JOBS`). Jobs
 *    for the same site never overlap on one node, and one slot stays free of renders (`NodeSlots`).
 *  - Polite HTTP `429` Cooldown + Wait Before Failover To Another Node:
 *    When an origin returns HTTP `429` (`outcome !== 'challenge'`), `AgentHubEngine` cools down both `siteId` and
 *    `ip:<publicIp>` in SQLite (`site_cooldowns`). Before any failover node
 *    re-attempts that host, the coordinator waits out the origin's full `Retry-After` header (or `15s` default throttle
 *    pause when `Retry-After` is absent). If `Retry-After` exceeds the caller's remaining `maxSeconds` budget, the `429`
 *    is returned directly to the caller without failing over to another IP.
 */
import { gunzip, readCapped, TooLarge } from './bytes';
import { sameBytes, SITE_ID_PATTERN } from './auth';
import { dispatchFetch, type DispatchOptions, MAX_WS_FRAME_BYTES } from './fetch-dispatch';
import { type FetchRequestShape, HostQueue, MAX_HOST_QUEUE_DEPTH, nodeJobOf, NodeSlots, PermanentJobError, sanitizeMaxJobs } from './job-queue';
import { MAX_RELAY_SEARCHES, relayReplyError, RELAY_TIMEOUT_MS, type RelayOptions, type RelayReplyBody, type RelayRequestBody } from './node-relay';
import { compareSemver, normalizeSemverVersion } from './update-check';
import type { ArtifactSetSummary } from './artifact-set';
import { type ArtifactSetPartAuthorization } from './artifact-upload';
import { MAX_ARTIFACT_CONTENT_BYTES } from './storage';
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

export const HOST_STICKY_TTL_MS = 30 * 60_000;
export const MAX_COOLDOWN_MS = 60 * 60_000;
export const MAX_REPLY_BYTES = 20 << 20; // 20 MiB decompressed cap
/**
 * Default ceiling on calls in flight to one origin host at once, across all worker nodes. Dispatch starts to that host
 * stay spaced by `pauseMs` (1s default) or Retry-After, and each Go node runs jobs for one site one after another
 * (`NodeSlots`), so real parallelism per origin is min(this, connected nodes).
 */
export const DEFAULT_MAX_HOST_CONCURRENCY = 5;
const utf8Encoder = new TextEncoder();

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

/** A node's answer, and what it uploaded ahead of it. */
export interface JobReply {
  bodyText: string;
  authorizedBlobs: Set<string>;
  sets: Map<string, ArtifactSetSummary>;
}

/** What a node may upload ahead of its reply, and what it has uploaded. */
interface JobUploads {
  jobNonce: string;
  siteId: string;
  /** The requests an upload may belong to. A relayed request makes its own, so it has no list. */
  requestIds?: Set<string>;
  authorizedBlobs: Set<string>;
  /** Verified set blocks (blob -> `<contentSha256>:<bytes>`) and accepted indexes (set ID -> hub-computed summary). */
  setBlocks: Map<string, string>;
  sets: Map<string, ArtifactSetSummary>;
  artifactPolicy?: ArtifactDispatchPolicy;
  uploadedObjects: number;
  uploadedStoredBytes: number;
  uploadedContentBytes: number;
}

const nothingUploaded = () => ({
  authorizedBlobs: new Set<string>(),
  setBlocks: new Map<string, string>(),
  sets: new Map<string, ArtifactSetSummary>(),
  uploadedObjects: 0,
  uploadedStoredBytes: 0,
  uploadedContentBytes: 0,
});

interface PendingJob extends JobUploads {
  jobId: string;
  ws: HubSocketLike;
  timer: ReturnType<typeof setTimeout>;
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
       * worker node. Lets callers tell politeness queueing apart from a slow fetch.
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

/** From this version on, a node's built-in Go hub follows every scrape option that `requestNeedsHub` lets through. */
export const MIN_RELAY_NODE_VERSION = '2.9.4';
/** The node allows 120 s per relayed request, plus the reply upload. */
export const NODE_RELAY_TIMEOUT_MS = RELAY_TIMEOUT_MS;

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

export function sanitizePublicIp(raw: string | null | undefined): string | undefined {
  const first = (raw ?? '').split(',')[0]?.trim() ?? '';
  if (!first || first.length > 45) return undefined;
  if (/^[0-9]{1,3}(\.[0-9]{1,3}){3}$/.test(first) || /^[0-9a-fA-F:]+$/.test(first)) {
    return first.toLowerCase();
  }
  return undefined;
}

export interface AgentHubDeps {
  getSockets: (tag?: string) => HubSocketLike[];
  cooldowns: CooldownStore;
  hostWindows: HostWindowStore;
  affinities: AffinityStore;
  hostHealth: HostHealthStore;
  siteStats: SiteStatsStore;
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
  readonly affinities: AffinityStore;
  readonly hostHealth: HostHealthStore;
  private readonly siteStats: SiteStatsStore;
  readonly selfHost?: string;
  readonly now: () => number;
  private readonly uuid: () => string;
  readonly sleep: (ms: number) => Promise<void>;
  private readonly pending = new Map<string, PendingJob>();
  /** Calls in flight per origin host. */
  readonly hostSlots: HostQueue;
  /** Held while a call waits out a host's pause and is sent. */
  readonly hostLocks: HostQueue;
  readonly nodeSlots: NodeSlots;
  private activeTrackerListVersion: string | null = null;
  private activeTrackerListFrames: string[] = [];
  private readonly pendingRelays = new Map<
    string,
    { nonce: string; siteId: string; userId: string; searchesLeft: number; privateSearches: boolean; uploads: JobUploads; resolve: (r: RelayReplyBody) => void }
  >();
  private lastIssuedJobStamp = 0;

  constructor(deps: AgentHubDeps) {
    this.getSockets = deps.getSockets;
    this.cooldowns = deps.cooldowns;
    this.hostWindows = deps.hostWindows;
    this.affinities = deps.affinities;
    this.hostHealth = deps.hostHealth;
    this.siteStats = deps.siteStats;
    this.selfHost = deps.selfHost;
    this.now = deps.now ?? Date.now;
    this.uuid = deps.uuid ?? (() => crypto.randomUUID());
    this.sleep = deps.sleep ?? ((ms) => new Promise<void>((resolve) => setTimeout(resolve, ms)));
    const atOnce = Math.floor(deps.maxHostConcurrency ?? DEFAULT_MAX_HOST_CONCURRENCY) || DEFAULT_MAX_HOST_CONCURRENCY;
    this.hostSlots = new HostQueue(Math.min(MAX_HOST_QUEUE_DEPTH, Math.max(1, atOnce)), this.now);
    this.hostLocks = new HostQueue(1, this.now);
    this.nodeSlots = new NodeSlots(this.now);
  }

  recordSocketJob(ws: HubSocketLike, fallback: AgentAttachment, kind: 'start' | 'ok' | 'err', floor = 0): AgentAttachment {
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

  recordHostPacing(host: string | null, nextAllowedAt: number): void {
    if (!host) return;
    const clamped = Math.min(this.now() + MAX_COOLDOWN_MS, nextAllowedAt);
    this.hostWindows.setNextAllowed(host, clamped);
  }

  /** When the next call to this host may start. */
  hostNextAllowed(host: string): number {
    return this.hostWindows.getNextAllowed(host, this.now());
  }

  /** The time to record for the next job sent to one of these nodes, later than that of every job before it. */
  nextJobStamp(nodes: Array<{ att: AgentAttachment }>, now: number): number {
    const statsList = nodes.map(({ att }) => ({ lastJobAt: att.lastJobAt }));
    return runFleetPlan({ statsList, now, lastStamp: this.lastIssuedJobStamp }).nextStamp ?? now;
  }

  private setStickyHost(host: string, siteId: string, now: number): void {
    this.affinities.setStickyHost(host, siteId, now + HOST_STICKY_TTL_MS);
  }

  private getStickySite(host: string, now: number): string | null {
    return this.affinities.getStickySite(host, now);
  }

  isNodeCooledDownForHost(host: string | null, att: AgentAttachment, now: number): boolean {
    if (!host) return false;
    if (this.cooldowns.isCooledDown(host, att.siteId, now)) return true;
    if (att.publicIp && this.cooldowns.isCooledDown(host, `ip:${att.publicIp}`, now)) return true;
    return false;
  }

  record429CooldownForNode(host: string, att: AgentAttachment, until: number): void {
    const expiresAt = Math.min(this.now() + MAX_COOLDOWN_MS, until);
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
  chooseCandidateForHost(
    host: string | null,
    job: FetchRequestShape | undefined,
    eligibleIn: Array<{ ws: HubSocketLike; att: AgentAttachment }>,
    virtualLastJobAt: Map<string, number>,
    now: number,
    wantSite?: string,
  ): { ws: HubSocketLike; att: AgentAttachment } {
    let eligible = eligibleIn;
    let pinnedBusy = false;
    const startsNow = (c: { att: AgentAttachment }) => this.nodeSlots.wouldStart(c.att, nodeJobOf([job], c.att));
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
          if (!eligible.some(startsNow) && this.nodeSlots.load(match.att) <= Math.min(...eligible.map((c) => this.nodeSlots.load(c.att)))) {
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
      const minLoad = Math.min(...eligible.map((c) => this.nodeSlots.load(c.att)));
      eligible = eligible.filter((c) => this.nodeSlots.load(c.att) === minLoad);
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

  activeSocketsBySite(): Array<{ ws: HubSocketLike; att: AgentAttachment }> {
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
   * Sends one whole API request to a connected node, which answers it with its built-in Go hub
   * (`internal/agent/relay.go`), and waits for the reply the node posts to `/agent/relay-reply`. Returns null when no
   * node can take it.
   * Delegates candidate ordering to Go `internal/fleet` (`fleet_plan` WASM op) and records Fleet job counters.
   */
  async relayToNode(envelope: RelayRequestBody, opts: RelayOptions & { timeoutMs?: number } = {}): Promise<NodeRelayResult | null> {
    const eligible = this.activeSocketsBySite().filter(
      ({ att }) =>
        !att.replaced &&
        nodeSupportsRelay(att.version) &&
        (!opts.needsBrowser || att.capabilities?.includes('browser-v1')) &&
        (!opts.site || att.siteId === opts.site),
    );
    if (eligible.length === 0) return null;
    const bySite = new Map(eligible.map((e) => [e.att.siteId, e]));
    const busy = new Set<string>();
    for (const p of this.pendingRelays.values()) busy.add(p.siteId);
    for (const { att } of eligible) if (this.nodeSlots.isBusy(att.siteId)) busy.add(att.siteId);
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
      const reply = await this.sendRelay(ws, att.siteId, envelope, opts);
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

  private sendRelay(ws: HubSocketLike, siteId: string, envelope: RelayRequestBody, opts: RelayOptions & { timeoutMs?: number }): Promise<RelayReplyBody> {
    const jobId = `rly_${this.uuid().replace(/-/g, '')}`;
    const nonce = this.uuid().replace(/-/g, '');
    return new Promise<RelayReplyBody>((resolve) => {
      const timer = setTimeout(() => {
        this.pendingRelays.delete(jobId);
        resolve(relayErrorReply(504, 'relay_timeout'));
      }, opts.timeoutMs ?? NODE_RELAY_TIMEOUT_MS);
      this.pendingRelays.set(jobId, {
        nonce,
        siteId,
        userId: envelope.userId ?? 'owner',
        searchesLeft: envelope.search ? MAX_RELAY_SEARCHES : 0,
        privateSearches: opts.privateSearches === true,
        uploads: {
          jobNonce: nonce,
          siteId,
          ...nothingUploaded(),
          ...(envelope.largeFiles
            ? {
                artifactPolicy: {
                  mode: 'sets',
                  retention: 'transient',
                  maxContentBytes: MAX_ARTIFACT_CONTENT_BYTES,
                  sets: envelope.largeFiles,
                  ...(opts.largeFilesOf !== undefined ? { setUserId: opts.largeFilesOf } : {}),
                },
              }
            : {}),
        },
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

  /**
   * Lets a node run one web search for the request it is answering, and returns whose request that is. Null when the
   * node is not answering it, or has used up the request's searches.
   */
  takeRelaySearch(jobId: string, nonce: string, siteId: string): { userId: string; isPrivate: boolean } | null {
    const p = this.hasPendingRelay(jobId, nonce, siteId) ? this.pendingRelays.get(jobId)! : null;
    if (!p || p.searchesLeft <= 0) return null;
    p.searchesLeft--;
    return { userId: p.userId, isPrivate: p.privateSearches };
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

  dispatchFetch(rawCallBody: string, trace: Record<string, string> = {}, opts: DispatchOptions = {}): Promise<AgentDispatchResult> {
    return dispatchFetch(this, rawCallBody, trace, opts);
  }

  /** Sends a job to a node and waits for the reply the node posts. */
  sendAndAwaitJob(job: {
    ws: HubSocketLike;
    siteId: string;
    call: unknown;
    trace: Record<string, string>;
    timeoutMs: number;
    requestIds: Set<string>;
    artifactPolicy?: ArtifactDispatchPolicy;
    robotsBypassHosts?: string[];
  }): Promise<JobReply> {
    const { ws, siteId, call, trace, timeoutMs, requestIds, artifactPolicy, robotsBypassHosts } = job;
    const jobId = this.uuid();
    const jobNonce = this.uuid();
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
        ...nothingUploaded(),
        ...(artifactPolicy ? { artifactPolicy } : {}),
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
    const job: JobUploads | undefined = this.pending.get(params.jobId) ?? this.pendingRelays.get(params.jobId)?.uploads;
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
    if (!params.requestId || job.requestIds?.has(params.requestId) === false) {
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
    stream = gunzip(request.body);
  } else if (encoding !== '' && encoding !== 'identity') {
    return { ok: false, status: 415, error: 'unsupported_encoding' };
  }
  try {
    return { ok: true, text: new TextDecoder().decode(await readCapped(stream, maxBytes)) };
  } catch (err) {
    return err instanceof TooLarge
      ? { ok: false, status: 413, error: 'too_large' }
      : { ok: false, status: 400, error: 'invalid_compressed_body' };
  }
}
