// Sends one fetch call to the nodes: picks a node per host, waits for the host's turn and the node's slot, sends, checks
// the reply, and tries another node when that can help. The rules are described at the top of `agent-hub.ts`.
import type { AgentAttachment, AgentDispatchResult, AgentHubEngine, ArtifactDispatchPolicy, HubSocketLike, JobReply } from './agent-hub';
import { type FetchRequestShape, type NodeJob, nodeJobOf, PermanentJobError } from './job-queue';
import { validatePublicHttpsTargetUrl } from './public-url';
import { extractPrimaryHost } from './request-host';
import { isChallengeItem } from './waf';

export const MAX_WS_FRAME_BYTES = 1 << 20; // the Go node refuses larger control frames
export const MAX_CALL_UTF8_BYTES = MAX_WS_FRAME_BYTES - 8_192; // leaves room for the rest of the dispatch frame
const DEFAULT_MAX_SECONDS = 60;
const MIN_JOB_TIMEOUT_MS = 5_000;
const MAX_JOB_TIMEOUT_MS = 300_000;
const DEFAULT_PAUSE_MS = 1_000;
const MAX_PAUSE_MS = 30_000;
/** How long a host is left alone after a 429 without `Retry-After`. */
const DEFAULT_429_WAIT_MS = 15_000;
/** How much longer than that wait the node that got the 429 is kept away from the host. */
const NODE_429_COOLDOWN_MS = 5 * 60_000;
/** Rounds of sending what is still unanswered, each to nodes that have not tried it. */
const MAX_ROUNDS = 4;
/** Times a batch gives its turn at the host back because its node got busy meanwhile, before it queues anyway. */
const MAX_TURNS_GIVEN_BACK = 3;

export interface DispatchOptions {
  preferredSite?: string;
  timeoutMs?: number;
  artifactPolicy?: ArtifactDispatchPolicy;
  robotsBypassHosts?: string[];
}

interface FetchCall {
  requests: FetchRequestShape[];
  options?: unknown;
  maxSeconds?: number;
}

interface CrawlResultItem {
  status?: number;
  outcome?: string;
  retryAfter?: string;
  problem?: unknown;
  [k: string]: unknown;
}

interface ConnectedNode {
  ws: HubSocketLike;
  att: AgentAttachment;
}

/** The requests one node gets in one round. */
interface NodeBatch extends ConnectedNode {
  indices: number[];
  hosts: string[];
  job: NodeJob;
}

interface BatchOutcome {
  /** Requests that another node should try. */
  retry: number[];
  hostWaitMs?: number;
  nodeWaitMs?: number;
  /** The host must be left alone for this long, which is more than the call has left. */
  blockedMs?: number;
  refused?: PermanentJobError;
  hubFault?: HubFault;
}

/** The hub's own queue failed, which says nothing about the node. */
class HubFault extends Error {
  constructor(cause: unknown) {
    super(cause instanceof Error ? cause.message : String(cause));
  }
}

type Failure = Extract<AgentDispatchResult, { ok: false }>;

const failure = (status: number, error: string, message: string): Failure => ({ ok: false, status, error, message });

const errorText = (e: unknown): string => (e instanceof Error ? e.message : String(e));

const wholeSeconds = (ms: number): number => Math.max(1, Math.ceil(ms / 1_000));

export async function dispatchFetch(
  engine: AgentHubEngine,
  rawCallBody: string,
  trace: Record<string, string>,
  opts: DispatchOptions,
): Promise<AgentDispatchResult> {
  try {
    const dispatch = new FetchDispatch(engine, readCall(rawCallBody), trace, opts);
    if (dispatch.connectedNodes().length === 0) return dispatch.noNode();
    return await engine.hostSlots.run(dispatch.hosts, () => dispatch.run(), dispatch.queueDeadlineAt);
  } catch (e) {
    return e instanceof PermanentJobError ? failure(e.status, e.code, e.message) : failure(503, 'hub_unavailable', errorText(e));
  }
}

function readCall(raw: string): FetchCall {
  if (new TextEncoder().encode(raw).byteLength > MAX_CALL_UTF8_BYTES) {
    throw new PermanentJobError(413, 'call_too_large', `call body exceeds ${MAX_CALL_UTF8_BYTES} UTF-8 bytes`);
  }
  let call: FetchCall | null;
  try {
    call = JSON.parse(raw) as FetchCall | null;
  } catch {
    throw new PermanentJobError(400, 'bad_json', 'invalid JSON body');
  }
  if (!Array.isArray(call?.requests) || call.requests.length === 0) {
    throw new PermanentJobError(400, 'bad_requests', 'requests must be a non-empty array');
  }
  return call;
}

const renderMode = (r: FetchRequestShape): string => (typeof r?.renderMode === 'string' ? r.renderMode.toLowerCase() : '');
const needsBrowser = (r: FetchRequestShape): boolean => r?.kind === 'render' || renderMode(r) === 'always' || r?.interact !== undefined;
const prefersBrowserOrPdf = (r: FetchRequestShape): boolean => needsBrowser(r) || r?.kind === 'pdf' || renderMode(r) === 'auto';

const can = (node: ConnectedNode, capability: string): boolean => Boolean(node.att.capabilities?.includes(capability));

/** The nodes that pass, or all of them when none does. */
function preferring(nodes: ConnectedNode[], wanted: boolean, passes: (node: ConnectedNode) => boolean): ConnectedNode[] {
  const subset = wanted ? nodes.filter(passes) : [];
  return subset.length > 0 ? subset : nodes;
}

function readPauseMs(options: unknown): number {
  const asked = (options as { pauseMs?: unknown } | null | undefined)?.pauseMs;
  const ms = typeof asked === 'number' ? Math.min(MAX_PAUSE_MS, Math.floor(asked)) : 0;
  return ms > 0 ? ms : DEFAULT_PAUSE_MS;
}

class FetchDispatch {
  readonly hosts: string[];
  readonly queueDeadlineAt: number;
  private readonly requests: FetchRequestShape[];
  private readonly maxSeconds: number;
  private readonly wantSite?: string;
  private readonly needsBrowser: boolean;
  private readonly prefersBrowserOrPdf: boolean;
  private readonly pauseMs: number;
  private readonly startedAt: number;
  private readonly deadlineAt: number;

  private readonly results: Array<CrawlResultItem | undefined>;
  private readonly triedSites: Array<Set<string>>;
  private readonly triedIps: Array<Set<string>>;
  private readonly sitesUsed: string[] = [];
  private lastError = 'dispatch failed';
  /** The reply to a call with one request, with whatever else the node said in it. */
  private singleReply?: string;
  private retryAfterBudgetExceeded = false;
  private longestBlockMs = 0;
  private hostWaitMs = 0;
  private nodeWaitMs = 0;

  constructor(
    private readonly engine: AgentHubEngine,
    private readonly call: FetchCall,
    private readonly trace: Record<string, string>,
    private readonly opts: DispatchOptions,
  ) {
    this.requests = call.requests;
    this.maxSeconds = call.maxSeconds && call.maxSeconds > 0 ? call.maxSeconds : DEFAULT_MAX_SECONDS;
    this.wantSite = opts.preferredSite?.trim().toLowerCase() || undefined;
    this.needsBrowser = this.requests.some(needsBrowser);
    this.prefersBrowserOrPdf = this.requests.some(prefersBrowserOrPdf);
    this.pauseMs = readPauseMs(call.options);
    this.hosts = [...new Set(this.requests.map((r) => extractPrimaryHost(r?.url)).filter((h) => h !== null))];
    this.startedAt = engine.now();
    this.deadlineAt = this.startedAt + this.maxSeconds * 1_000;
    this.queueDeadlineAt = opts.timeoutMs !== undefined ? this.startedAt + opts.timeoutMs : this.deadlineAt;
    this.results = this.requests.map(() => undefined);
    this.triedSites = this.requests.map(() => new Set());
    this.triedIps = this.requests.map(() => new Set());
  }

  /** The connected nodes that can take this call. */
  connectedNodes(): ConnectedNode[] {
    return this.engine
      .activeSocketsBySite()
      .filter((node) => (!this.wantSite || node.att.siteId === this.wantSite) && (!this.needsBrowser || can(node, 'browser-v1')));
  }

  noNode(): Failure {
    const site = this.wantSite;
    if (!this.needsBrowser) {
      return failure(503, 'no_agents', site ? `Worker node '${site}' is not connected` : 'No remote worker nodes are currently connected');
    }
    return failure(
      503,
      'browser_worker_required',
      site
        ? `Worker node '${site}' is offline or does not have browser rendering enabled (enable allow_no_sandbox_browser in the Home Assistant add-on configuration, or connect a worker with Chromium enabled).`
        : 'Browser rendering is not enabled on any connected worker node. Enable allow_no_sandbox_browser in the Home Assistant add-on configuration, or connect a worker with Chromium enabled.',
    );
  }

  async run(): Promise<AgentDispatchResult> {
    this.hostWaitMs = Math.max(0, this.engine.now() - this.startedAt);
    let pending = this.requests.map((_, i) => i);
    for (let round = 0; pending.length > 0 && round < MAX_ROUNDS; round++) {
      const nodes = this.connectedNodes();
      if (nodes.length === 0) break;
      const batches = this.assign(pending, nodes);
      if (batches.length === 0) {
        if (this.triedSites.every((sites) => sites.size === 0)) return this.allCoolingDown();
        break;
      }
      // Claimed before anything is awaited, so overlapping calls see these nodes as busy and use free ones.
      for (const { att, job } of batches) this.engine.nodeSlots.claim(att.siteId, job);
      const outcomes = await Promise.all(batches.map((batch) => this.runBatch(batch)));

      this.hostWaitMs += Math.max(...outcomes.map((o) => o.hostWaitMs ?? 0));
      this.nodeWaitMs = Math.max(this.nodeWaitMs, ...outcomes.map((o) => o.nodeWaitMs ?? 0));
      const fault = outcomes.find((o) => o.hubFault)?.hubFault;
      if (fault) throw fault;
      const refused = outcomes.find((o) => o.refused)?.refused;
      if (refused) throw refused;
      const blocked = outcomes.map((o) => o.blockedMs).filter((ms) => ms !== undefined);
      if (blocked.length > 0) {
        this.retryAfterBudgetExceeded = true;
        this.longestBlockMs = Math.max(...blocked);
        break;
      }
      pending = outcomes.flatMap((o) => o.retry).sort((a, b) => a - b);
    }
    return this.answer();
  }

  /** Splits the requests over nodes. Requests to one host go to one node when it may still try them all. */
  private assign(pending: number[], nodes: ConnectedNode[]): NodeBatch[] {
    const now = this.engine.now();
    const bySite = new Map<string, ConnectedNode & { indices: number[]; hosts: Set<string> }>();
    const nodeOfHost = new Map<string, ConnectedNode>();
    // Nodes chosen in this round count as just used, in the order they were chosen.
    const usedAt = new Map<string, number>();
    const firstStamp = pending.length > 1 ? this.engine.nextJobStamp(nodes, now) : now;
    let choices = 0;

    for (const index of pending) {
      const request = this.requests[index]!;
      const host = extractPrimaryHost(request?.url);
      const eligible = this.eligible(index, host, nodes, now);
      if (eligible.length === 0) continue;
      let node = host ? nodeOfHost.get(host) : undefined;
      if (!node || !eligible.some((c) => c.att.siteId === node!.att.siteId)) {
        node = this.engine.chooseCandidateForHost(host, request, eligible, usedAt, now, this.wantSite);
        usedAt.set(node.att.siteId, firstStamp + ++choices);
        if (host) nodeOfHost.set(host, node);
      }
      const batch = bySite.get(node.att.siteId) ?? { ...node, indices: [], hosts: new Set<string>() };
      bySite.set(node.att.siteId, batch);
      batch.indices.push(index);
      if (host) batch.hosts.add(host);
    }
    return [...bySite.values()].map((batch) => ({
      ...batch,
      hosts: [...batch.hosts],
      job: nodeJobOf(batch.indices.map((i) => this.requests[i]), batch.att),
    }));
  }

  private eligible(index: number, host: string | null, nodes: ConnectedNode[], now: number): ConnectedNode[] {
    const open = nodes.filter(
      ({ att }) =>
        !this.triedSites[index]!.has(att.siteId) &&
        !(att.publicIp && this.triedIps[index]!.has(att.publicIp)) &&
        (this.wantSite !== undefined || !this.engine.isNodeCooledDownForHost(host, att, now)),
    );
    const fitting = preferring(open, this.prefersBrowserOrPdf, (n) => can(n, 'browser-v1') || can(n, 'pdf-v1'));
    // A node without `site-doc-v1` cannot finish a feed over the byte cap.
    return preferring(fitting, Boolean(this.requests[index]?.siteDoc), (n) => can(n, 'site-doc-v1'));
  }

  private allCoolingDown(): Failure {
    const now = this.engine.now();
    const waitMs = Math.max(0, ...this.hosts.map((h) => this.engine.hostNextAllowed(h) - now));
    return {
      ...failure(429, 'all_agents_rate_limited', 'all connected remote sites are currently in 429 cooldown for this host'),
      retryAfterBudgetExceeded: now + waitMs > this.deadlineAt,
      ...(waitMs > 0 ? { retryAfterSec: wholeSeconds(waitMs) } : {}),
    };
  }

  private async runBatch(batch: NodeBatch): Promise<BatchOutcome> {
    const { ws, att, indices } = batch;
    for (const i of indices) this.triedSites[i]!.add(att.siteId);
    try {
      const { reply, ...waits } = await this.sendInTurn(batch);
      if (!reply) return { ...waits, retry: [] };
      this.engine.recordSocketJob(ws, att, 'ok');
      this.sitesUsed.push(att.siteId);
      return { ...waits, retry: this.readReply(batch, reply) };
    } catch (e) {
      if (e instanceof HubFault) return { retry: [], hubFault: e };
      if (e instanceof PermanentJobError) return { retry: [], refused: e };
      this.lastError = errorText(e);
      this.engine.recordSocketJob(ws, att, 'err');
      for (const host of batch.hosts) this.unpin(host, att);
      return { retry: indices };
    } finally {
      this.engine.nodeSlots.release(att.siteId, batch.job);
    }
  }

  /** Sends a batch once its node can take it and its hosts may be asked again. No reply means they may not in time. */
  private async sendInTurn(batch: NodeBatch): Promise<{ reply?: JobReply; hostWaitMs: number; nodeWaitMs: number; blockedMs?: number }> {
    const { engine } = this;
    let hostWaitMs = 0;
    let nodeWaitMs = 0;
    for (let givenBack = 0; ; givenBack++) {
      // First the node, without holding the hosts' turn: a call behind a busy node must not block calls to the same
      // host on free nodes.
      const askedAt = engine.now();
      if (engine.nodeSlots.mustWait(batch.att, batch.job)) {
        await engine.nodeSlots.run(batch.att, batch.job, async () => undefined, this.queueDeadlineAt);
      }
      const nodeFreeAt = engine.now();
      nodeWaitMs += Math.max(0, nodeFreeAt - askedAt);

      const turn = await engine.hostLocks
        .run(batch.hosts, () => this.takeTurn(batch, givenBack >= MAX_TURNS_GIVEN_BACK), this.queueDeadlineAt)
        .catch((e: unknown) => {
          throw e instanceof PermanentJobError ? e : new HubFault(e);
        });
      // `turn.at` was read inside the lock, so a later holder's pause never counts as this call's wait.
      hostWaitMs += Math.max(0, turn.at - nodeFreeAt);
      if (turn.blockedMs !== undefined) return { hostWaitMs, nodeWaitMs, blockedMs: turn.blockedMs };
      if (turn.sent) return { reply: await turn.sent, hostWaitMs, nodeWaitMs: nodeWaitMs + turn.slotWaitMs };
    }
  }

  /**
   * Runs holding the turn of the batch's hosts: waits out their pause or `Retry-After`, sends, and sets the next allowed
   * start from that moment, so that starts to one host stay at least the pause apart. Returns without sending when the
   * wait is longer than the call, or when the node got busy meanwhile.
   */
  private async takeTurn(
    batch: NodeBatch,
    sendAnyway: boolean,
  ): Promise<{ at: number; blockedMs?: number; sent?: Promise<JobReply>; slotWaitMs: number }> {
    const { engine } = this;
    const now = engine.now();
    const waitMs = Math.max(0, ...batch.hosts.map((h) => engine.hostNextAllowed(h) - now));
    if (waitMs > 0) {
      if (now + waitMs > this.deadlineAt) return { at: now, blockedMs: waitMs, slotWaitMs: 0 };
      await engine.sleep(waitMs);
    }
    const askedAt = engine.now();
    if (!sendAnyway && engine.nodeSlots.mustWait(batch.att, batch.job)) return { at: askedAt, slotWaitMs: 0 };

    let at = askedAt;
    let slotWaitMs = 0;
    let markSent!: () => void;
    const isSent = new Promise<void>((resolve) => {
      markSent = resolve;
    });
    const sent = engine.nodeSlots.run(
      batch.att,
      batch.job,
      () => {
        slotWaitMs = Math.max(0, engine.now() - askedAt);
        const reply = this.send(batch);
        at = engine.now();
        for (const host of batch.hosts) engine.recordHostPacing(host, at + this.pauseMs);
        markSent();
        return reply;
      },
      this.queueDeadlineAt,
    );
    await Promise.race([isSent, sent.then(() => undefined, () => undefined)]);
    return { at, sent, slotWaitMs };
  }

  private send({ ws, att, indices }: NodeBatch): Promise<JobReply> {
    const now = this.engine.now();
    const node = this.engine.recordSocketJob(ws, att, 'start', now + this.sitesUsed.length);
    const maxSeconds = Math.min(this.maxSeconds, wholeSeconds(this.deadlineAt - now));
    const requests = indices.map((i) => this.requests[i]!);
    return this.engine.sendAndAwaitJob({
      ws,
      siteId: att.siteId,
      call: { ...this.call, maxSeconds, requests },
      trace: this.trace,
      timeoutMs: this.opts.timeoutMs ?? Math.max(MIN_JOB_TIMEOUT_MS, Math.min(MAX_JOB_TIMEOUT_MS, maxSeconds * 1_000 + 10_000)),
      requestIds: new Set(requests.map((r) => r?.id).filter((id): id is string => typeof id === 'string' && id !== '')),
      artifactPolicy: artifactPolicyFor(node, this.opts.artifactPolicy),
      robotsBypassHosts: this.opts.robotsBypassHosts,
    });
  }

  /** Keeps the results of a reply and returns the requests that another node should try. */
  private readReply({ att, indices }: NodeBatch, reply: JobReply): number[] {
    let parsed: { results?: CrawlResultItem[] };
    try {
      parsed = JSON.parse(reply.bodyText) as { results?: CrawlResultItem[] };
    } catch {
      this.lastError = `invalid JSON reply from ${att.siteId}`;
      return indices;
    }
    if (!Array.isArray(parsed.results) || parsed.results.length !== indices.length) {
      this.lastError = `mismatched result count from ${att.siteId}`;
      return indices;
    }
    const now = this.engine.now();
    const isPrivate = this.opts.artifactPolicy?.setUserId !== undefined;
    const retry: number[] = [];
    parsed.results.forEach((raw, n) => {
      const index = indices[n]!;
      const item = checkedItem(raw, this.requests[index]!, reply, isPrivate, this.engine.selfHost);
      this.results[index] = item;
      if (this.recordResult(index, item, att, now)) retry.push(index);
    });
    if (this.requests.length === 1) this.singleReply = JSON.stringify({ ...parsed, results: this.results });
    return retry;
  }

  /** Remembers how the host answered. Returns whether another node should try this request. */
  private recordResult(index: number, item: CrawlResultItem, att: AgentAttachment, now: number): boolean {
    const { engine } = this;
    const host = extractPrimaryHost(this.requests[index]?.url);
    const retryAfterMs = parseExactRetryAfterMs(item.retryAfter, now);
    if (host) {
      const ttfbMs = (item.timing as { ttfbMs?: unknown } | undefined)?.ttfbMs;
      const wafVendor = (item.waf as { vendor?: unknown } | undefined)?.vendor;
      engine.hostHealth.recordOutcome({
        host,
        status: typeof item.status === 'number' ? item.status : 0,
        outcome: typeof item.outcome === 'string' ? item.outcome : 'error',
        ...(typeof ttfbMs === 'number' ? { ttfbMs } : {}),
        ...(retryAfterMs !== null ? { retryAfterMs } : {}),
        ...(typeof wafVendor === 'string' ? { wafVendor } : {}),
        now,
      });
      engine.recordHostPacing(host, now + Math.max(this.pauseMs, engine.hostHealth.getRecommendedPauseMs(host)));
    }

    if (item.status === 429 && !isChallengeItem(item)) {
      const waitMs = retryAfterMs ?? DEFAULT_429_WAIT_MS;
      if (att.publicIp) this.triedIps[index]!.add(att.publicIp);
      if (host) {
        engine.record429CooldownForNode(host, att, now + waitMs + NODE_429_COOLDOWN_MS);
        engine.affinities.deleteStickyHost(host);
        engine.recordHostPacing(host, now + waitMs);
      }
      if (this.wantSite) return false;
      // Another node only tries when the call can wait as long as the site asked.
      const inTime = now + waitMs <= this.deadlineAt;
      if (!inTime) this.retryAfterBudgetExceeded = true;
      return inTime;
    }
    if (!isNodeFailure(item, this.requests[index]!)) return false;
    if (host) this.unpin(host, att);
    return !this.wantSite && now + this.pauseMs <= this.deadlineAt;
  }

  private unpin(host: string, att: AgentAttachment): void {
    const { affinities, now } = this.engine;
    if (affinities.getStickySite(host, now()) === att.siteId) affinities.deleteStickyHost(host);
  }

  private answer(): AgentDispatchResult {
    const overBudget = this.retryAfterBudgetExceeded ? { retryAfterBudgetExceeded: true } : {};
    const results = this.results.filter((r) => r !== undefined);
    if (results.length < this.requests.length) {
      if (this.longestBlockMs === 0) return { ...failure(502, 'agent_failed', this.lastError), ...overBudget };
      const retryAfterSec = wholeSeconds(this.longestBlockMs);
      return {
        ...failure(429, 'rate_limited', `origin Retry-After requires waiting ${retryAfterSec}s (exceeds ${this.maxSeconds}s request budget)`),
        ...overBudget,
        retryAfterSec,
      };
    }
    const bodyText =
      this.singleReply !== undefined && this.sitesUsed.length === 1
        ? this.singleReply
        : JSON.stringify({ results, summary: summarize(results), durationMs: Math.max(0, this.engine.now() - this.startedAt) });
    return {
      ok: true,
      siteId: [...new Set(this.sitesUsed)].join('+'),
      bodyText,
      queueWaitMs: { hostMs: this.hostWaitMs, nodeMs: this.nodeWaitMs },
      ...overBudget,
    };
  }
}

/** The artifact policy, without what this node does not know. */
function artifactPolicyFor(node: AgentAttachment, policy: ArtifactDispatchPolicy | undefined): ArtifactDispatchPolicy | undefined {
  if (!policy || !node.capabilities?.includes('artifacts-v1')) return undefined;
  if (!policy.sets || node.capabilities.includes('artifact-sets-v1')) return policy;
  const { sets: _sets, setUserId: _setUserId, ...plain } = policy;
  return plain.mode === 'r2' ? plain : undefined;
}

/**
 * A node's result, with what the hub knows better. `id` and `url` are those of the request, a URL the node reports must
 * be public, and only artifacts this job uploaded may be named.
 */
function checkedItem(
  raw: CrawlResultItem,
  request: FetchRequestShape,
  { authorizedBlobs, sets }: JobReply,
  isPrivate: boolean,
  selfHost: string | undefined,
): CrawlResultItem {
  const item: CrawlResultItem = {
    ...raw,
    ...(typeof request?.id === 'string' ? { id: request.id } : {}),
    url: String(request?.url ?? ''),
  };
  keepPublicUrl(item, 'finalUrl', selfHost);
  item.actionResults = withPublicUrls(item.actionResults, selfHost);
  item.actions = withPublicUrls(item.actions, selfHost);
  const interact = item.interact as Record<string, unknown> | undefined;
  if (interact && typeof interact === 'object' && !Array.isArray(interact)) {
    item.interact = { ...interact, actionResults: withPublicUrls(interact.actionResults, selfHost) };
  }
  if (item.artifact !== undefined) {
    const blob = (item.artifact as { blobSha256?: unknown } | null)?.blobSha256;
    if (typeof blob !== 'string' || !authorizedBlobs.has(blob.trim().toLowerCase())) delete item.artifact;
  }
  if (item.artifactSet !== undefined) {
    // Described by what the hub itself read from the index.
    const stored = sets.get(String((item.artifactSet as { id?: unknown } | null)?.id ?? ''));
    if (stored) item.artifactSet = isPrivate ? { ...stored, visibility: 'private' } : stored;
    else delete item.artifactSet;
  }
  return item;
}

function keepPublicUrl(record: Record<string, unknown>, field: string, selfHost: string | undefined): void {
  const raw = record[field];
  if (raw === undefined) return;
  const checked = typeof raw === 'string' && raw.trim() ? validatePublicHttpsTargetUrl(raw, selfHost) : null;
  if (checked?.ok) record[field] = checked.normalized;
  else delete record[field];
}

function withPublicUrls(actions: unknown, selfHost: string | undefined): unknown {
  if (!Array.isArray(actions)) return actions;
  return actions.map((action: unknown) => {
    if (!action || typeof action !== 'object' || Array.isArray(action)) return action;
    const copy = { ...(action as Record<string, unknown>) };
    keepPublicUrl(copy, 'beforeUrl', selfHost);
    keepPublicUrl(copy, 'afterUrl', selfHost);
    return copy;
  });
}

/** Errors that any node would give: a rule of the site, an invalid request, or an action that does not fit the page. */
const SAME_ON_EVERY_NODE =
  /robots\.txt|interact action \d+|selector_not_found|\bselector\b[\s\S]{0,120}\bnot found\b|invalid_|validation|unsupported protocol|refusing connection to non-public ip/i;

/** The node got no answer from the site, and another node might. A browser session lives on one node only. */
function isNodeFailure(item: CrawlResultItem, request: FetchRequestShape): boolean {
  return (
    !item.status &&
    item.outcome === 'error' &&
    !SAME_ON_EVERY_NODE.test(String(item.problem ?? '')) &&
    !(request?.interact as { sessionId?: unknown } | null | undefined)?.sessionId &&
    !isAdapterSourceTimeout(request, item.problem)
  );
}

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

/** The milliseconds a `Retry-After` header asks for (RFC 9110), without a cap; null when absent or invalid. */
export function parseExactRetryAfterMs(rawRetryAfter: unknown, now: number): number | null {
  const text = typeof rawRetryAfter === 'string' ? rawRetryAfter.trim() : '';
  if (/^\d+$/.test(text)) return Number.isFinite(Number(text)) ? Number(text) * 1_000 : null;
  const date = Date.parse(text);
  return Number.isFinite(date) ? Math.max(0, date - now) : null;
}

function summarize(results: CrawlResultItem[]) {
  const byOutcome: Record<string, number> = {};
  const byStatus: Record<string, number> = {};
  for (const r of results) {
    const outcome = String(r.outcome ?? 'error');
    const status = String(r.status ?? 0);
    byOutcome[outcome] = (byOutcome[outcome] ?? 0) + 1;
    byStatus[status] = (byStatus[status] ?? 0) + 1;
  }
  return { total: results.length, byOutcome, byStatus };
}
