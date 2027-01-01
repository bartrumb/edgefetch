/**
 * The state and the sockets of one hub shard (`AgentHubEngine`), and the router that hands every fetch call to the nodes
 * (`routeFetchToNodes`). The hub itself never requests a site.
 *
 * Who gets what is decided in Go: internal/fleet (nodes and their job slots) and internal/nodecall (a call and its
 * replies). In short:
 *  - A host stays with one node for 30 minutes, so that a site sees one address. A new host goes to the node whose address
 *    was used longest ago. When the host's node is busy, a freer one takes the call.
 *  - At most `maxHostConcurrency` calls are in flight to one host (`hostSlots`), and their starts are a pause apart
 *    (`hostLocks`).
 *  - A node runs as many jobs at once as it announces, up to 4, never two for one site, with one slot free of renders
 *    (`NodeSlots`).
 *  - After a 429, the node and others with its address leave the host alone. Another node tries only once the time the site
 *    asked for has passed, and only if the caller can wait that long.
 */
import { gunzip, readCapped, TooLarge } from './bytes';
import { sameBytes } from './auth';
import { dispatchFetch, type DispatchOptions, MAX_WS_FRAME_BYTES } from './fetch-dispatch';
import { HostQueue, MAX_HOST_QUEUE_DEPTH, type NodeJob, NodeSlots, PermanentJobError } from './job-queue';
import { MAX_RELAY_SEARCHES, RELAY_TIMEOUT_MS, type RelayOptions, type RelayReplyBody, type RelayRequestBody } from './node-relay';
import type { ArtifactSetSummary } from './artifact-set';
import { type ArtifactSetPartAuthorization } from './artifact-upload';
import { MAX_ARTIFACT_CONTENT_BYTES } from './storage';
import { callCoreWasm } from './wasm-bridge';

export interface FleetPlanResult {
  order?: string[];
  foldedStats?: SiteStatsRecord;
  nextStamp?: number;
  shardOrder?: string[];
}

export function runFleetPlan(req: Record<string, unknown>): FleetPlanResult {
  return callCoreWasm<FleetPlanResult>('fleet_plan', req);
}

/** What a node says about itself, in its headers or its `agent_hello`. */
export interface NodeHello {
  arch?: string | null;
  version?: string | null;
  goVersion?: string | null;
  browserVersion?: string | null;
  browserSandbox?: string | boolean | null;
  browserConfinement?: string | null;
  trackerListVersion?: string | null;
  publicIp?: string | null;
  capabilities?: string[] | null;
  maxJobs?: string | number | null;
}

type CleanHello = Partial<
  Pick<AgentAttachment, 'arch' | 'version' | 'goVersion' | 'browserVersion' | 'browserSandbox' | 'browserConfinement' | 'trackerListVersion' | 'publicIp' | 'capabilities' | 'maxJobs'>
> & { relay?: boolean };

/** What can be believed of it, decided in Go (`fleet.Hello`). `relay` is set for a version that can answer whole requests. */
const cleanHello = (hello: unknown): CleanHello =>
  hello && typeof hello === 'object' && !Array.isArray(hello) ? callCoreWasm<CleanHello>('node_hello', hello) : {};

/** The part of `nodecall.Round` that a call knows. */
interface CallRound {
  requests: object[];
  pending: number[];
  tried: string[][];
  hosts: string[];
  nodes: AgentAttachment[];
  onlySite: string | undefined;
  needsBrowser: boolean;
  policy: ArtifactDispatchPolicy | undefined;
}

/** `nodecall.Assignment` */
interface Assignment {
  batches: Array<{ siteId: string; requests: number[]; hosts: string[]; job: NodeJob; policy?: ArtifactDispatchPolicy }>;
  pins: Record<string, string>;
  pinMs: number;
  eligibleNodes: number;
}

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
  browserConfinement?: string;
  trackerListVersion?: string;
  publicIp?: string;
  capabilities?: string[];
  /** Jobs this node runs at once, as announced, at most 4. Absent means 1. */
  maxJobs?: number;
  connectedAt: number;
  lastJobAt: number;
  jobsOk: number;
  jobsErr: number;
  replaced?: boolean;
}

/** The connected nodes, as the dashboard and `GET /agents` show them. */
export interface FleetView {
  connected: number;
  distinctPublicIps: number;
  trackerListVersion: string | null;
  agents: AgentAttachment[];
}

export function fleetView(nodes: AgentAttachment[], trackerListVersion: string | null): FleetView {
  if (nodes.length === 0) {
    return { connected: 0, distinctPublicIps: 0, trackerListVersion, agents: [] };
  }
  const { order, distinctPublicIps } = callCoreWasm<{ order: number[]; distinctPublicIps: number }>('fleet_view', {
    nodes: nodes.map((n) => ({ siteId: n.siteId, publicIp: n.publicIp })),
  });
  return {
    connected: order.length,
    distinctPublicIps,
    trackerListVersion,
    agents: order.map((i) => nodes[i]!),
  };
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
  /**
   * The bodies are pictures for search results: each is kept as it came, under the hash of its bytes, once it proves to
   * be an image. `userId` is whose private storage they go to. Never sent to the node.
   */
  photo?: { userId?: string };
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
  | { ok: true; setUserId?: string; photo?: { userId?: string } }
  | { ok: false; status: number; error: string };

/** `uploadclaim.Amount`: what one job uploaded, gzipped and unpacked. */
interface UploadAmount {
  objects: number;
  storedBytes: number;
  contentBytes: number;
}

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
  /** The nodes and addresses (`ip:…`) that leave this host alone for now. */
  coolingFor(host: string, now: number): string[];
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
  get(host: string): HostHealthRecord | null;
  set(record: HostHealthRecord): void;
  listHosts(limit?: number): HostHealthRecord[];
  clearAll(): void;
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
  uploaded: UploadAmount;
}

const nothingUploaded = () => ({
  authorizedBlobs: new Set<string>(),
  setBlocks: new Map<string, string>(),
  sets: new Map<string, ArtifactSetSummary>(),
  uploaded: { objects: 0, storedBytes: 0, contentBytes: 0 },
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
       * (FIFO per-host lock + `pauseMs` / Retry-After pacing) and `nodeMs` behind other jobs on the chosen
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

export interface NodeRelayResult {
  siteId: string;
  reply: RelayReplyBody;
}

function relayErrorReply(status: number, code: string): RelayReplyBody {
  return callCoreWasm<RelayReplyBody>('fleet_relay_error', { status, code });
}

function isOpenSocket(ws: HubSocketLike): boolean {
  return typeof ws.readyState !== 'number' || ws.readyState === 1;
}

function retireSocket(ws: HubSocketLike, reason: string, code = 1000): void {
  const raw = ws.deserializeAttachment();
  if (raw && typeof raw === 'object') {
    ws.serializeAttachment({ ...(raw as AgentAttachment), replaced: true });
  }
  try {
    ws.close(code, reason);
  } catch {
    // already closed
  }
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
    { ws: HubSocketLike; nonce: string; siteId: string; userId: string; searchesLeft: number; privateSearches: boolean; uploads: JobUploads; resolve: (r: RelayReplyBody) => void }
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
    const replaced = Boolean(raw && typeof raw === 'object' && (raw as Partial<AgentAttachment>).replaced === true);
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
    if (!replaced && isOpenSocket(ws)) {
      try {
        ws.serializeAttachment(fresh);
      } catch {
        // socket closed concurrently before stats update
      }
    }
    return fresh;
  }

  private static readonly MAX_HOST_RATE_LIMIT_ENTRIES = 2_048;
  private readonly hostRateLimitedUntil = new Map<string, number>();

  recordHostPacing(host: string | null, nextAllowedAt: number): void {
    if (!host) return;
    this.hostWindows.setNextAllowed(host, nextAllowedAt);
  }

  /** Marks that host's wait window came from an explicit origin 429 / Retry-After response. */
  recordHostRateLimit(host: string | null, until: number): void {
    if (!host || until <= 0) return;
    const now = this.now();
    if (until <= now) {
      this.hostRateLimitedUntil.delete(host);
      return;
    }
    const prev = this.hostRateLimitedUntil.get(host) ?? 0;
    if (until <= prev) return;
    if (!this.hostRateLimitedUntil.has(host) && this.hostRateLimitedUntil.size >= AgentHubEngine.MAX_HOST_RATE_LIMIT_ENTRIES) {
      for (const [k, exp] of this.hostRateLimitedUntil) {
        if (exp <= now) this.hostRateLimitedUntil.delete(k);
      }
      while (this.hostRateLimitedUntil.size >= AgentHubEngine.MAX_HOST_RATE_LIMIT_ENTRIES) {
        const oldest = this.hostRateLimitedUntil.keys().next().value;
        if (oldest === undefined) break;
        this.hostRateLimitedUntil.delete(oldest);
      }
    }
    this.hostRateLimitedUntil.delete(host);
    this.hostRateLimitedUntil.set(host, until);
  }

  /** Reports whether host is currently under an active origin 429 / Retry-After cooldown (as opposed to normal pauseMs spacing). */
  isHostRateLimited(host: string, now = this.now()): boolean {
    if (this.cooldowns.coolingFor(host, now).length > 0) return true;
    const until = this.hostRateLimitedUntil.get(host) ?? 0;
    if (until <= now) {
      if (until > 0) this.hostRateLimitedUntil.delete(host);
      return false;
    }
    return true;
  }

  /** When the next call to this host may start. */
  hostNextAllowed(host: string): number {
    return this.hostWindows.getNextAllowed(host, this.now());
  }

  /** Keeps a node, and others with its address, away from a host. */
  coolDownNode(host: string, { siteId, publicIp }: AgentAttachment, until: number): void {
    this.cooldowns.setCooldown(host, siteId, until);
    if (publicIp) this.cooldowns.setCooldown(host, `ip:${publicIp}`, until);
  }

  /** Splits the open requests of a call over the nodes. */
  assign({ hosts, nodes, ...call }: CallRound): Assignment {
    const now = this.now();
    return callCoreWasm<Assignment>('node_call_assign', {
      ...call,
      nodes: nodes.map((att) => ({
        siteId: att.siteId,
        publicIp: att.publicIp,
        capabilities: att.capabilities,
        maxJobs: att.maxJobs,
        connectedAt: att.connectedAt,
        lastJobAt: Math.max(att.lastJobAt, this.siteStats.getStats(att.siteId)?.lastJobAt ?? 0),
        jobs: this.nodeSlots.claimed(att.siteId),
      })),
      cooling: Object.fromEntries(hosts.map((host) => [host, this.cooldowns.coolingFor(host, now)])),
      pins: Object.fromEntries(hosts.map((host) => [host, this.affinities.getStickySite(host, now) ?? ''])),
      now,
      lastStamp: this.lastIssuedJobStamp,
    });
  }

  /** Attaches metadata onto a newly accepted node WebSocket, retiring any stale duplicate socket for that siteId. */
  registerAgent(ws: HubSocketLike, siteId: string, hello: NodeHello = {}): AgentAttachment {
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
    const { relay: _relay, ...about } = cleanHello(hello);
    const att: AgentAttachment = {
      siteId: normalized,
      arch: 'unknown',
      ...about,
      connectedAt: this.now(),
      lastJobAt: prev?.lastJobAt ?? 0,
      jobsOk: prev?.jobsOk ?? 0,
      jobsErr: prev?.jobsErr ?? 0,
    };
    ws.serializeAttachment(att);
    return att;
  }

  /** Takes over what a connected node says about itself in an `agent_hello`, or in a `tracker_list_ack`. */
  updateAgentHello(ws: HubSocketLike, hello: NodeHello): AgentAttachment | null {
    const raw = ws.deserializeAttachment();
    if (!isAttachment(raw)) return null;
    const { relay: _relay, publicIp: _publicIp, ...about } = cleanHello(hello);
    const updated: AgentAttachment = { ...raw, ...about };
    ws.serializeAttachment(updated);
    return updated;
  }

  /** Sends the currently active tracker list frames (if any) to a newly connected or reconnected agent socket. */
  sendCurrentTrackerListToSocket(ws: HubSocketLike): void {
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
    const cleanVer = cleanHello({ trackerListVersion: version }).trackerListVersion ?? null;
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
        const att = ws.deserializeAttachment();
        if (isAttachment(att) && att.trackerListVersion === cleanVer) continue;
        this.sendCurrentTrackerListToSocket(ws);
      }
    }
  }

  /** Called from `webSocketClose` / `webSocketError` so in-flight jobs fail over immediately to another node. */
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

  /** Closes every live socket of one site (its token was revoked or rotated) with policy violation code 1008 and fails its in-flight jobs. */
  retireSite(siteId: string, reason: string, code = 1008): number {
    const normalized = siteId.trim().toLowerCase();
    let closed = 0;
    for (const ws of this.getSockets(`site:${normalized}`)) {
      this.abortJobsForSocket(ws, reason);
      retireSocket(ws, reason, code);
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
    let unreachReply: RelayReplyBody | null = null;
    for (const relay of [...this.pendingRelays.values()]) {
      if (relay.ws === ws) {
        unreachReply ??= relayErrorReply(502, 'relay_node_unreachable');
        relay.resolve(unreachReply);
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
    const active = this.activeSocketsBySite();
    if (active.length === 0) return null;
    const bySite = new Map(active.map((e) => [e.att.siteId, e]));
    const busy = new Set<string>();
    const relaysBySite = new Map<string, number>();
    for (const p of this.pendingRelays.values()) {
      busy.add(p.siteId);
      relaysBySite.set(p.siteId, (relaysBySite.get(p.siteId) ?? 0) + 1);
    }
    for (const { att } of active) if (this.nodeSlots.isBusy(att.siteId)) busy.add(att.siteId);
    const stats: Record<string, SiteStatsRecord[]> = {};
    for (const { att } of active) {
      const s = this.siteStats.getStats(att.siteId);
      if (s) stats[att.siteId] = [s];
    }
    const order =
      runFleetPlan({
        candidates: active.map(({ att }) => ({
          siteId: att.siteId,
          publicIp: att.publicIp,
          lastJobAt: att.lastJobAt,
          connectedAt: att.connectedAt,
          version: att.version,
          capabilities: att.capabilities,
          replaced: att.replaced,
        })),
        relayFilter: {
          ...(opts.needsBrowser ? { needsBrowser: true } : {}),
          ...(opts.site ? { site: opts.site } : {}),
        },
        busy: [...busy],
        stats,
      }).order ?? [];
    if (order.length === 0) return null;
    if (opts.stickyHost && !opts.site) {
      const sticky = this.affinities.getStickySite(opts.stickyHost, this.now());
      const stickyEntry = sticky ? bySite.get(sticky) : undefined;
      const cap = Math.max(1, stickyEntry?.att.maxJobs ?? 1);
      const load = (relaysBySite.get(sticky ?? '') ?? 0) + (sticky ? this.nodeSlots.claimed(sticky).length : 0);
      const hostReady = this.hostWindows.getNextAllowed(opts.stickyHost, this.now()) <= this.now();
      if (sticky && stickyEntry && load < cap && hostReady) {
        const idx = order.indexOf(sticky);
        if (idx > 0) {
          order.splice(idx, 1);
          order.unshift(sticky);
        }
      }
    }

    for (let attempt = 0; attempt < order.length; attempt++) {
      const { ws, att } = bySite.get(order[attempt]!)!;
      this.recordSocketJob(ws, att, 'start');
      const reply = await this.sendRelay(ws, att.siteId, envelope, opts);
      const { action, record } = callCoreWasm<{ action: 'retry' | 'return'; record: '' | 'ok' | 'err' }>('fleet_relay_judge', {
        status: reply.status,
        bodyB64: reply.bodyB64 && reply.bodyB64.length <= 4096 ? reply.bodyB64 : '',
        hasMore: attempt + 1 < order.length,
      });
      if (record) this.recordSocketJob(ws, att, record);
      if (action === 'retry') continue;
      if (opts.stickyHost && reply.status >= 200 && reply.status < 400) {
        this.affinities.setStickyHost(opts.stickyHost, att.siteId, this.now() + 30 * 60_000);
      }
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
        this.affinities.clearSite(siteId);
        if (isOpenSocket(ws)) {
          try {
            ws.close(1011, 'relay_timeout');
          } catch {
            // socket already closed
          }
        }
        resolve(relayErrorReply(504, 'relay_timeout'));
      }, opts.timeoutMs ?? RELAY_TIMEOUT_MS);
      this.pendingRelays.set(jobId, {
        ws,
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

  /** Lists all currently connected nodes and their health, version, and publicIp metadata. */
  listAgents(): FleetView {
    return fleetView(this.activeSocketsBySite().map(({ att }) => att), this.activeTrackerListVersion);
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
      this.hostRateLimitedUntil.clear();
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
    const { setUserId: _setUserId, photo: _photo, ...framePolicy } = artifactPolicy ?? {};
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

  /** The job that a node answers: only the node it was sent to, with the job's nonce, may. */
  private claimedJob<T extends { jobNonce: string; siteId: string }>(
    job: T | undefined,
    { jobNonce, siteId }: { jobNonce: string; siteId: string },
  ): { job: T } | { job?: undefined; refused: { ok: false; status: number; error: string } } {
    if (!job) return { refused: { ok: false, status: 404, error: 'unknown_or_expired_job' } };
    const isItsNode = jobNonce.length > 0 && sameBytes(jobNonce, job.jobNonce) && siteId.trim().toLowerCase() === job.siteId;
    return isItsNode ? { job } : { refused: { ok: false, status: 403, error: 'invalid_job_credentials' } };
  }

  verifyPendingJob(jobId: string, jobNonce: string, siteId: string): boolean {
    return this.claimedJob(this.pending.get(jobId), { jobNonce, siteId }).job !== undefined;
  }

  /** Says whether a node may upload a body ahead of its reply, as Go decides (`uploadclaim.Job`), and keeps count. */
  authorizeArtifactUpload(params: AuthorizeArtifactUploadParams): AuthorizeArtifactUploadResult {
    const claimed = this.claimedJob<JobUploads>(this.pending.get(params.jobId) ?? this.pendingRelays.get(params.jobId)?.uploads, params);
    if (!claimed.job) return claimed.refused;
    const { job } = claimed;
    const { setPart, blobSha256: blob = '', setContent, setIndex, requestId } = params;
    const policy = job.artifactPolicy;
    const { used, refusal, authorizedBlob } = callCoreWasm<{
      used: UploadAmount;
      refusal: { status: number; error: string } | null;
      authorizedBlob?: string;
    }>('upload_allow', {
      job: {
        mode: policy?.mode,
        takesSets: Boolean(policy?.sets),
        retention: policy?.retention,
        maxContentBytes: policy?.maxContentBytes,
        used: job.uploaded,
        useDefaultLimit: true,
      },
      upload: {
        retention: params.retention,
        storedBytes: params.storedBytes,
        contentBytes: params.contentBytes,
        setPart,
        blobSha256: blob,
        // A relayed request makes its own requests, so any name will do.
        ofJob: Boolean(requestId) && job.requestIds?.has(requestId) !== false,
        arrived: params.confirmOnly,
        lacksBlocks: setIndex?.blocks.some(([b, content]) => job.setBlocks.get(b) !== content),
      },
    });
    job.uploaded = used;
    if (refusal) return { ok: false, status: refusal.status, error: refusal.error };
    if (setPart) {
      // Set parts never count as artifacts of the reply.
      if (setContent && blob) job.setBlocks.set(blob, setContent);
      if (setIndex) job.sets.set(setIndex.summary.id, setIndex.summary);
      return { ok: true, ...(policy?.setUserId !== undefined ? { setUserId: policy.setUserId } : {}) };
    }
    if (authorizedBlob) job.authorizedBlobs.add(authorizedBlob);
    return { ok: true, ...(policy?.photo ? { photo: policy.photo } : {}) };
  }

  /** Takes a job off the list, so that it can be answered once. */
  private finishJob(jobId: string, jobNonce: string, siteId: string, answer: (job: PendingJob) => void): CompleteJobResult {
    const claimed = this.claimedJob(this.pending.get(jobId), { jobNonce, siteId });
    if (!claimed.job) return claimed.refused;
    clearTimeout(claimed.job.timer);
    this.pending.delete(jobId);
    answer(claimed.job);
    return { ok: true, status: 200 };
  }

  failJob(jobId: string, jobNonce: string, siteId: string, reason: string, permanent = true): CompleteJobResult {
    return this.finishJob(jobId, jobNonce, siteId, (job) => {
      const { status, message } = callCoreWasm<{ status: number; message: string }>('node_job_failure', {
        siteId: job.siteId,
        reason,
        permanent,
      });
      job.reject(permanent ? new PermanentJobError(status, reason, message) : new Error(message));
    });
  }

  completeJob(jobId: string, jobNonce: string, siteId: string, bodyText: string): CompleteJobResult {
    return this.finishJob(jobId, jobNonce, siteId, ({ resolve, authorizedBlobs, sets }) => resolve({ bodyText, authorizedBlobs, sets }));
  }
}

/** `auto` picks any connected node; `agent` is the same and is kept for callers that pin a `site`. */
export type FetchTarget = 'auto' | 'agent';

/** The answer to a fetch call. `via` names the nodes that gave it, if any did. */
export interface RoutedFetch {
  status: number;
  bodyText: string;
  via?: string;
  retryAfter?: string;
  queueWaitMs?: { hostMs: number; nodeMs: number };
}

/**
 * Sends a fetch call to the connected nodes. The coordinator already retries other nodes and waits out `Retry-After`; when
 * no node can serve the call the caller gets that error. The hub itself never requests the site.
 */
export async function routeFetchToNodes(params: {
  site?: string;
  body: string;
  trace: Record<string, string>;
  callAgent: (body: string, trace: Record<string, string>, site?: string) => Promise<AgentDispatchResult>;
}): Promise<RoutedFetch> {
  const { site, body, trace, callAgent } = params;
  const out = await callAgent(body, trace, site).catch((e: unknown): Extract<AgentDispatchResult, { ok: false }> => ({
    ok: false,
    status: 503,
    error: 'hub_unavailable',
    message: e instanceof Error ? e.message : 'coordinator reset during dispatch',
  }));
  const formatted = callCoreWasm<{ status: number; via?: string; bodyText?: string; retryAfter?: string }>(
    'node_routed_reply',
    out.ok
      ? { ok: true, siteId: out.siteId }
      : { ok: false, status: out.status, error: out.error, message: out.message, retryAfterSec: out.retryAfterSec ?? 0 },
  );
  if (out.ok) return { status: formatted.status, bodyText: out.bodyText, via: formatted.via, queueWaitMs: out.queueWaitMs };
  return {
    status: formatted.status,
    bodyText: formatted.bodyText ?? '',
    ...(formatted.retryAfter ? { retryAfter: formatted.retryAfter } : {}),
  };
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
