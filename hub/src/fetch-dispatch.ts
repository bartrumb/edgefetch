// Sends one fetch call to the nodes: waits for the host's turn and the node's slot, sends, and tries another node when
// that can help. Go (internal/nodecall) reads the call, picks the nodes and judges their replies.
import type { AgentAttachment, AgentDispatchResult, AgentHubEngine, ArtifactDispatchPolicy, HostHealthRecord, HubSocketLike, JobReply } from './agent-hub';
import { type NodeJob, PermanentJobError } from './job-queue';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

// Pre-WASM input caps pinned to `nodecall.ShapeOfReply()` (module load must make 0 WASM calls).
export const MAX_WS_FRAME_BYTES = 1 << 20;
export const MAX_CALL_UTF8_BYTES = MAX_WS_FRAME_BYTES - 8_192;

export interface DispatchOptions {
  preferredSite?: string;
  timeoutMs?: number;
  artifactPolicy?: ArtifactDispatchPolicy;
  robotsBypassHosts?: string[];
}

type Json = Record<string, unknown>;

/** What the rules need to know about a request (`nodecall.Request`). */
interface RequestFacts {
  id?: string;
  url: string;
  host?: string;
}

/** `nodecall.Call` */
interface CallFacts {
  requests: RequestFacts[];
  hosts: string[];
  needsBrowser: boolean;
  maxSeconds: number;
  pauseMs: number;
}

interface FetchCall {
  /** The call as the caller sent it. */
  raw: Json & { requests: Json[] };
  facts: CallFacts;
}

interface HostHealthRecords {
  [host: string]: HostHealthRecord;
}

/** `nodecall.Judged` */
interface Judged {
  changes: Array<{ path: Array<string | number>; value?: unknown }>;
  tryAnother?: boolean;
  overBudget?: boolean;
  hostWaitMs?: number;
  coolNodeMs?: number;
  unpin?: boolean;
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
  /** The artifact policy, without what this node does not know. */
  policy?: ArtifactDispatchPolicy;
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

/** What the caller gets when no node answered, in the words of Go (`nodecall.Unanswered`). */
function unanswered(why: { reason: string; site?: string; needsBrowser?: boolean; waitMs?: number; maxSeconds?: number; problem?: string }): Failure {
  const { status, code, message, retryAfterSec } = callCoreWasm<{ status: number; code: string; message: string; retryAfterSec?: number }>(
    'node_call_unanswered',
    why,
  );
  return { ...failure(status, code, message), ...(retryAfterSec ? { retryAfterSec } : {}) };
}

const errorText = (e: unknown): string => (e instanceof Error ? e.message : String(e));

export async function dispatchFetch(
  engine: AgentHubEngine,
  rawCallBody: string,
  trace: Record<string, string>,
  opts: DispatchOptions,
): Promise<AgentDispatchResult> {
  try {
    const active = engine.activeSocketsBySite();
    const { call, hasEligibleNode } = readCall(rawCallBody, active, opts.preferredSite);
    const dispatch = new FetchDispatch(engine, call, trace, opts);
    if (!hasEligibleNode) return dispatch.noNode();
    return await engine.hostSlots.run(dispatch.hosts, () => dispatch.run(), dispatch.queueDeadlineAt);
  } catch (e) {
    return e instanceof PermanentJobError ? failure(e.status, e.code, e.message) : failure(503, 'hub_unavailable', errorText(e));
  }
}

function readCall(
  raw: string,
  active: ConnectedNode[],
  preferredSite?: string,
): { call: FetchCall; hasEligibleNode: boolean } {
  if (
    raw.length > MAX_CALL_UTF8_BYTES ||
    (raw.length * 3 > MAX_CALL_UTF8_BYTES && new TextEncoder().encode(raw).byteLength > MAX_CALL_UTF8_BYTES)
  ) {
    throw new PermanentJobError(413, 'call_too_large', `call body exceeds ${MAX_CALL_UTF8_BYTES} UTF-8 bytes`);
  }
  const { call, refusal, hasEligibleNode } = callCoreWasmRaw<{
    call: CallFacts;
    refusal: { status: number; code: string; message: string } | null;
    hasEligibleNode: boolean;
  }>(
    'node_call_read',
    {
      nodes: active.map(({ att }) => ({ siteId: att.siteId, capabilities: att.capabilities })),
      onlySite: preferredSite?.trim().toLowerCase() ?? '',
    },
    raw,
  );
  if (refusal) throw new PermanentJobError(refusal.status, refusal.code, refusal.message);
  return { call: { raw: JSON.parse(raw) as FetchCall['raw'], facts: call }, hasEligibleNode };
}

class FetchDispatch {
  readonly hosts: string[];
  readonly queueDeadlineAt: number;
  private readonly facts: CallFacts;
  private readonly wantSite?: string;
  private readonly startedAt: number;
  private readonly deadlineAt: number;

  private readonly results: Array<Json | undefined>;
  /** For each request, the nodes and addresses (`ip:…`) that must not get it again. */
  private readonly tried: string[][];
  private readonly sitesUsed: string[] = [];
  private lastError = '';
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
    this.facts = call.facts;
    this.hosts = call.facts.hosts;
    this.wantSite = opts.preferredSite?.trim().toLowerCase() || undefined;
    this.startedAt = engine.now();
    this.deadlineAt = Math.round(this.startedAt + this.facts.maxSeconds * 1_000);
    this.queueDeadlineAt = opts.timeoutMs !== undefined ? Math.round(this.startedAt + opts.timeoutMs) : this.deadlineAt;
    this.results = this.facts.requests.map(() => undefined);
    this.tried = this.facts.requests.map(() => []);
  }

  noNode(): Failure {
    return unanswered({ reason: 'no_nodes', site: this.wantSite, needsBrowser: this.facts.needsBrowser });
  }

  async run(): Promise<AgentDispatchResult> {
    this.hostWaitMs = Math.max(0, this.engine.now() - this.startedAt);
    const { maxRounds } = getReplyShape();
    let pending = this.results.map((_, i) => i);
    for (let round = 0; pending.length > 0 && round < maxRounds; round++) {
      const nodes = this.engine.activeSocketsBySite();
      if (nodes.length === 0) break;
      const { batches, eligibleNodes } = this.assign(pending, nodes);
      if (eligibleNodes === 0) {
        if (this.tried.every((names) => names.length === 0)) return this.noNode();
        break;
      }
      if (batches.length === 0) {
        if (this.tried.every((names) => names.length === 0)) return this.allCoolingDown();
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
      pending = outcomes.flatMap((o) => o.retry);
    }
    return this.answer();
  }

  /** Splits the requests over nodes, and remembers which node each host stays with. */
  private assign(pending: number[], nodes: ConnectedNode[]): { batches: NodeBatch[]; eligibleNodes: number } {
    const { batches, pins, pinMs, eligibleNodes } = this.engine.assign({
      requests: this.facts.requests,
      pending,
      tried: this.tried,
      hosts: this.hosts,
      nodes: nodes.map(({ att }) => att),
      onlySite: this.wantSite,
      needsBrowser: this.facts.needsBrowser,
      policy: this.opts.artifactPolicy,
    });
    const now = this.engine.now();
    for (const [host, siteId] of Object.entries(pins)) this.engine.affinities.setStickyHost(host, siteId, now + pinMs);
    return {
      eligibleNodes,
      batches: batches.map(({ siteId, requests, ...batch }) => ({
        ...nodes.find((n) => n.att.siteId === siteId)!,
        indices: requests,
        ...batch,
      })),
    };
  }

  private allCoolingDown(): Failure {
    const now = this.engine.now();
    const waitMs = Math.max(0, ...this.hosts.map((h) => this.engine.hostNextAllowed(h) - now));
    return {
      ...unanswered({ reason: 'cooling', waitMs }),
      retryAfterBudgetExceeded: now + waitMs > this.deadlineAt,
    };
  }

  private async runBatch(batch: NodeBatch): Promise<BatchOutcome> {
    const { ws, att, indices } = batch;
    for (const i of indices) this.tried[i]!.push(att.siteId);
    try {
      const { reply, queueTimedOut, ...waits } = await this.sendInTurn(batch);
      if (queueTimedOut) {
        return {
          ...waits,
          retry: [],
          refused: new PermanentJobError(504, 'timeout', 'Timed out waiting for host politeness pause or node turn'),
        };
      }
      if (!reply) return { ...waits, retry: [] };
      const retry = this.readReply(batch, reply);
      this.engine.recordSocketJob(ws, att, 'ok');
      this.sitesUsed.push(att.siteId);
      return { ...waits, retry };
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
  private async sendInTurn(batch: NodeBatch): Promise<{ reply?: JobReply; hostWaitMs: number; nodeWaitMs: number; blockedMs?: number; queueTimedOut?: boolean }> {
    const { engine } = this;
    let hostWaitMs = 0;
    let nodeWaitMs = 0;
    for (let givenBack = 0; ; givenBack++) {
      // First the node, without holding the hosts' turn: a call behind a busy node must not block calls to the same
      // host on free nodes.
      const askedAt = engine.now();
      if (engine.nodeSlots.mustWait(batch.att, batch.job)) {
        try {
          await engine.nodeSlots.run(batch.att, batch.job, async () => undefined, this.queueDeadlineAt);
        } catch (e: unknown) {
          if (e instanceof PermanentJobError && e.status === 504) {
            return { hostWaitMs, nodeWaitMs: nodeWaitMs + Math.max(0, engine.now() - askedAt), queueTimedOut: true };
          }
          throw e;
        }
      }
      const nodeFreeAt = engine.now();
      nodeWaitMs += Math.max(0, nodeFreeAt - askedAt);

      const { maxTurnsGivenBack } = getReplyShape();
      const turn = await engine.hostLocks
        .run(batch.hosts, () => this.takeTurn(batch, givenBack >= maxTurnsGivenBack), this.queueDeadlineAt)
        .catch((e: unknown) => {
          throw e instanceof PermanentJobError ? e : new HubFault(e);
        });
      // `turn.at` was read inside the lock, so a later holder's pause never counts as this call's wait.
      hostWaitMs += Math.max(0, turn.at - nodeFreeAt);
      if (turn.blockedMs !== undefined) return { hostWaitMs, nodeWaitMs, blockedMs: turn.blockedMs };
      if (turn.timedOut) return { hostWaitMs, nodeWaitMs, queueTimedOut: true };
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
  ): Promise<{ at: number; blockedMs?: number; timedOut?: boolean; sent?: Promise<JobReply>; slotWaitMs: number }> {
    const { engine } = this;
    const now = engine.now();
    const waitMs = Math.max(0, ...batch.hosts.map((h) => engine.hostNextAllowed(h) - now));
    if (waitMs > 0) {
      if (now + waitMs > this.deadlineAt) {
        if (batch.hosts.some((h) => engine.isHostRateLimited(h, now))) {
          return { at: now, blockedMs: waitMs, slotWaitMs: 0 };
        }
        return { at: now, timedOut: true, slotWaitMs: 0 };
      }
      if (now + waitMs > this.queueDeadlineAt) return { at: now, timedOut: true, slotWaitMs: 0 };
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
        for (const host of batch.hosts) engine.recordHostPacing(host, at + this.facts.pauseMs);
        markSent();
        return reply;
      },
      this.queueDeadlineAt,
    );
    await Promise.race([isSent, sent.then(() => undefined, () => undefined)]);
    return { at, sent, slotWaitMs };
  }

  private send({ ws, att, indices, policy }: NodeBatch): Promise<JobReply> {
    const now = this.engine.now();
    this.engine.recordSocketJob(ws, att, 'start', now + this.sitesUsed.length);
    const { maxSeconds, timeoutMs } = callCoreWasm<{ maxSeconds: number; timeoutMs: number }>('node_call_budget', {
      maxCallSeconds: this.facts.maxSeconds,
      remainingMs: this.deadlineAt - now,
      ...(this.opts.timeoutMs !== undefined ? { overrideTimeoutMs: this.opts.timeoutMs } : {}),
    });
    const rawOpts =
      this.call.raw.options && typeof this.call.raw.options === 'object' && !Array.isArray(this.call.raw.options)
        ? (this.call.raw.options as Record<string, unknown>)
        : {};
    return this.engine.sendAndAwaitJob({
      ws,
      siteId: att.siteId,
      call: {
        ...this.call.raw,
        maxSeconds,
        options: { ...rawOpts, pauseMs: this.facts.pauseMs },
        requests: indices.map((i) => this.call.raw.requests[i]),
      },
      trace: this.trace,
      timeoutMs,
      requestIds: new Set(indices.flatMap((i) => this.facts.requests[i]!.id ?? [])),
      artifactPolicy: policy,
      robotsBypassHosts: this.opts.robotsBypassHosts,
    });
  }

  /** Keeps the results of a reply and returns the requests that another node should try. */
  private readReply({ att, indices }: NodeBatch, reply: JobReply): number[] {
    let parsed: { results?: Json[] };
    try {
      parsed = JSON.parse(reply.bodyText) as { results?: Json[] };
    } catch {
      this.lastError = `invalid JSON reply from ${att.siteId}`;
      return indices;
    }
    const { results } = parsed;
    if (!Array.isArray(results) || results.length !== indices.length) {
      this.lastError = `mismatched result count from ${att.siteId}`;
      return indices;
    }
    const retry: number[] = [];
    this.judge(att, indices, results, reply).forEach((judged, n) => {
      const index = indices[n]!;
      this.results[index] = corrected(results[n]!, judged.changes);
      this.remember(index, judged, att);
      if (judged.tryAnother) retry.push(index);
    });
    if (this.results.length === 1) {
      const existingTrace = (parsed as { trace?: unknown }).trace;
      const trace = Array.isArray(existingTrace) && existingTrace.length > 0 ? existingTrace : collectTrace(this.results as Json[]);
      this.singleReply = JSON.stringify({ ...parsed, results: this.results, ...(trace.length > 0 ? { trace } : {}) });
    }
    return retry;
  }

  private judge(att: AgentAttachment, indices: number[], results: Json[], { authorizedBlobs, sets }: JobReply): Judged[] {
    const { engine } = this;
    const shape = getReplyShape();
    const allRequests = indices.map((i) => this.facts.requests[i]!);
    const baseMeta = {
      blobs: [...authorizedBlobs],
      sets: Object.fromEntries(sets),
      private: this.opts.artifactPolicy?.setUserId !== undefined,
      selfHost: engine.selfHost,
      now: engine.now(),
      deadlineAt: this.deadlineAt,
      pauseMs: this.facts.pauseMs,
      onlyThisNode: this.wantSite !== undefined,
    };
    const allJudged: Judged[] = [];
    let cursor = 0;
    while (cursor < results.length) {
      const chunkReqs: CallFacts['requests'] = [];
      const chunkParts: string[] = [];
      const chunkHosts = new Set<string>();
      const baseBytes = utf8Encoder.encode(JSON.stringify({ ...baseMeta, requests: [], health: {} })).byteLength;
      let usedBytes = baseBytes + 2; // surrounding '[' and ']'
      while (cursor < results.length) {
        const req = allRequests[cursor]!;
        const reqBytes = utf8Encoder.encode(JSON.stringify(req)).byteLength + 1;
        const host = req.host;
        const hostHealth = host && !chunkHosts.has(host) ? engine.hostHealth.get(host) : null;
        const healthBytes = hostHealth ? utf8Encoder.encode(JSON.stringify([hostHealth.host, hostHealth])).byteLength + 2 : 0;
        let partJson = serializeJudgedOne(results[cursor]!, MAX_WASM_JUDGED_BUDGET, shape);
        let partBytes = utf8Encoder.encode(partJson).byteLength + 1;
        if (chunkParts.length > 0 && usedBytes + reqBytes + healthBytes + partBytes > MAX_WASM_JUDGED_BUDGET) {
          break;
        }
        if (chunkParts.length === 0 && usedBytes + reqBytes + healthBytes + partBytes > MAX_WASM_JUDGED_BUDGET) {
          partJson = serializeJudgedOne(results[cursor]!, Math.max(16_384, MAX_WASM_JUDGED_BUDGET - usedBytes - reqBytes - healthBytes), shape);
          partBytes = utf8Encoder.encode(partJson).byteLength + 1;
        }
        chunkReqs.push(req);
        chunkParts.push(partJson);
        if (host) chunkHosts.add(host);
        usedBytes += reqBytes + healthBytes + partBytes;
        cursor++;
      }
      const meta = {
        ...baseMeta,
        requests: chunkReqs,
        health: Object.fromEntries([...chunkHosts].flatMap((h) => engine.hostHealth.get(h) ?? []).map((record) => [record.host, record])),
      };
      const { results: judged, health } = callCoreWasmRaw<{ results: Judged[]; health: HostHealthRecords }>(
        'node_reply_judge',
        meta,
        `[${chunkParts.join(',')}]`,
      );
      for (const record of Object.values(health)) engine.hostHealth.set(record);
      allJudged.push(...judged);
    }
    return allJudged;
  }

  /** Remembers what a result says about its host and about the node there. */
  private remember(index: number, judged: Judged, att: AgentAttachment): void {
    const { engine } = this;
    const { host } = this.facts.requests[index]!;
    const now = engine.now();
    if (judged.overBudget) this.retryAfterBudgetExceeded = true;
    if (judged.coolNodeMs && att.publicIp) this.tried[index]!.push(`ip:${att.publicIp}`);
    if (!host) return;
    if (judged.coolNodeMs) engine.coolDownNode(host, att, now + judged.coolNodeMs);
    if (judged.coolNodeMs && judged.hostWaitMs) engine.recordHostRateLimit(host, now + judged.hostWaitMs);
    if (judged.unpin) this.unpin(host, att);
    if (judged.hostWaitMs) engine.recordHostPacing(host, now + judged.hostWaitMs);
  }

  private unpin(host: string, att: AgentAttachment): void {
    const { affinities, now } = this.engine;
    if (affinities.getStickySite(host, now()) === att.siteId) affinities.deleteStickyHost(host);
  }

  private answer(): AgentDispatchResult {
    const overBudget = this.retryAfterBudgetExceeded ? { retryAfterBudgetExceeded: true } : {};
    const results = this.results.filter((r) => r !== undefined);
    if (results.length < this.results.length) {
      const why =
        this.longestBlockMs === 0
          ? { reason: 'failed', problem: this.lastError }
          : { reason: 'blocked', waitMs: this.longestBlockMs, maxSeconds: this.facts.maxSeconds };
      return { ...unanswered(why), ...overBudget };
    }
    const trace = collectTrace(results);
    if (this.singleReply !== undefined && this.sitesUsed.length === 1) {
      return {
        ok: true,
        siteId: this.sitesUsed[0]!,
        bodyText: this.singleReply,
        queueWaitMs: { hostMs: this.hostWaitMs, nodeMs: this.nodeWaitMs },
        ...overBudget,
      };
    }
    const { summary, siteId } = callCoreWasm<{ summary: unknown; siteId: string }>('fetch_summary', {
      results: results.map(({ outcome, status }) => ({ outcome, status })),
      sitesUsed: this.sitesUsed,
    });
    const bodyText = JSON.stringify({
      results,
      summary,
      durationMs: Math.max(0, this.engine.now() - this.startedAt),
      ...(trace.length > 0 ? { trace } : {}),
    });
    return {
      ok: true,
      siteId,
      bodyText,
      queueWaitMs: { hostMs: this.hostWaitMs, nodeMs: this.nodeWaitMs },
      ...overBudget,
    };
  }
}

function collectTrace(results: Json[]): unknown[] {
  const out: unknown[] = [];
  for (const item of results) {
    if (item && typeof item === 'object' && Array.isArray((item as { trace?: unknown }).trace)) {
      out.push(...((item as { trace: unknown[] }).trace));
    }
  }
  return out;
}
/** Wire projection contract owned by Go (`nodecall.ShapeOfReply`). */
interface ReplyShape {
  addressFields: string[];
  actionFields: string[];
  bodyStatuses: number[];
  bodyBytes: number;
  textBytes: number;
  headerBytes: number;
  maxActions: number;
  maxFrameBytes: number;
  maxCallBytes: number;
  maxRounds: number;
  maxTurnsGivenBack: number;
}

let cachedReplyShape: ReplyShape | null = null;
const getReplyShape = (): ReplyShape => (cachedReplyShape ??= callCoreWasm<ReplyShape>('node_reply_shape', {}));
/** Combined `meta + judgedPart` target well below `maxWasmInputBytes` (`4_259_840` B). */
const MAX_WASM_JUDGED_BUDGET = 4_000_000;

const utf8Encoder = new TextEncoder();

function sliceUtf8(s: string, maxBytes: number): string {
  if (s.length * 3 <= maxBytes) return s;
  const { read } = utf8Encoder.encodeInto(s, new Uint8Array(maxBytes));
  return s.slice(0, read ?? 0);
}

function capFailClosed(s: string, maxBytes: number): string {
  if (s.length > maxBytes) return '';
  return s.length * 3 <= maxBytes || utf8Encoder.encode(s).byteLength <= maxBytes ? s : '';
}

const isRecord = (v: unknown): v is Json => Boolean(v && typeof v === 'object' && !Array.isArray(v));

function projectHeaders(raw: unknown, maxHeaderBytes: number, maxValBytes: number): Json | undefined {
  if (!isRecord(raw)) return undefined;
  const entries = Object.entries(raw)
    .filter((entry): entry is [string, string] => typeof entry[1] === 'string')
    .sort((a, b) => a[0].length + a[1].length - (b[0].length + b[1].length));
  const out: Json = {};
  let used = 2; // '{}'
  for (const [k, v] of entries) {
    const key = sliceUtf8(k, 256);
    const val = sliceUtf8(v, maxValBytes);
    const cost = utf8Encoder.encode(JSON.stringify(key)).byteLength + utf8Encoder.encode(JSON.stringify(val)).byteLength + 2;
    if (used + cost > maxHeaderBytes) break;
    out[key] = val;
    used += cost;
  }
  return out;
}

function projectActions(list: unknown, shape: ReplyShape): unknown[] | undefined {
  if (!Array.isArray(list)) return undefined;
  const cap = Math.min(list.length, shape.maxActions + 1);
  const out: unknown[] = new Array(cap);
  for (let i = 0; i < cap; i++) {
    const item = list[i];
    if (!isRecord(item)) {
      out[i] = 0;
      continue;
    }
    let projected: Json | undefined;
    for (const k of shape.addressFields) {
      if (item[k] !== undefined) {
        projected ??= {};
        projected[k] = typeof item[k] === 'string' ? capFailClosed(item[k], shape.textBytes) : null;
      }
    }
    out[i] = projected ?? 0;
  }
  return out;
}

/** Projects one result to the narrow Go-owned `ReplyShape`, shrinking only `bodyStart` (never `headers`) if over `budget`. */
function serializeJudgedOne(result: Json, budget: number, shape: ReplyShape): string {
  const obj = isRecord(result) ? result : {};
  const part: Json = {};
  if (typeof obj.status === 'number') part.status = obj.status;
  if (typeof obj.outcome === 'string') part.outcome = sliceUtf8(obj.outcome, 128);
  if (typeof obj.problem === 'string') part.problem = sliceUtf8(obj.problem, shape.textBytes);
  if (typeof obj.retryAfter === 'string') part.retryAfter = sliceUtf8(obj.retryAfter, 256);
  if (typeof obj.retryAfterMs === 'number') part.retryAfterMs = obj.retryAfterMs;
  if (isRecord(obj.timing) && typeof obj.timing.ttfbMs === 'number') part.timing = { ttfbMs: obj.timing.ttfbMs };
  if (isRecord(obj.waf)) {
    part.waf = typeof obj.waf.vendor === 'string' ? { vendor: sliceUtf8(obj.waf.vendor, 128) } : {};
  }
  for (const k of shape.addressFields) {
    if (obj[k] !== undefined) part[k] = typeof obj[k] === 'string' ? capFailClosed(obj[k], shape.textBytes) : null;
  }
  for (const af of shape.actionFields) {
    const projected = projectActions(obj[af], shape);
    if (projected) part[af] = projected;
  }
  if (isRecord(obj.interact)) {
    const iar = projectActions(obj.interact.actionResults, shape);
    if (iar) part.interact = { actionResults: iar };
  }
  if (obj.artifact !== undefined) {
    part.artifact = isRecord(obj.artifact) && typeof obj.artifact.blobSha256 === 'string'
      ? { blobSha256: capFailClosed(obj.artifact.blobSha256, 256) }
      : null;
  }
  if (obj.artifactSet !== undefined) {
    part.artifactSet = isRecord(obj.artifactSet) && typeof obj.artifactSet.id === 'string'
      ? { id: capFailClosed(obj.artifactSet.id, 256) }
      : null;
  }
  if (typeof obj.status === 'number' && shape.bodyStatuses.includes(obj.status)) {
    const h = projectHeaders(obj.headers, shape.headerBytes, shape.textBytes);
    if (h) part.headers = h;
    if (typeof obj.bodyEncoding === 'string') part.bodyEncoding = sliceUtf8(obj.bodyEncoding, 64);
    if (obj.body !== undefined) part.bodyStart = sliceUtf8(String(obj.body), shape.bodyBytes);
  }
  let raw = JSON.stringify(part);
  for (const bodyLimit of [8_192, 2_048, 0]) {
    if (utf8Encoder.encode(raw).byteLength <= budget) return raw;
    if (typeof part.bodyStart !== 'string') break;
    if (bodyLimit === 0) delete part.bodyStart;
    else part.bodyStart = sliceUtf8(part.bodyStart, bodyLimit);
    raw = JSON.stringify(part);
  }
  if (utf8Encoder.encode(raw).byteLength > budget) {
    const lists = [...shape.actionFields.map((af) => part[af]), isRecord(part.interact) ? part.interact.actionResults : undefined];
    for (const list of lists) {
      if (!Array.isArray(list)) continue;
      for (const item of list) {
        if (!isRecord(item)) continue;
        for (const k of shape.addressFields) {
          if (typeof item[k] === 'string' && item[k].length > 256) item[k] = '';
        }
      }
    }
    raw = JSON.stringify(part);
  }
  return raw;
}

/** A node's result with the changes Go asks for. */
function corrected(result: Json, changes: Judged['changes']): Json {
  const target: Json = result && typeof result === 'object' && !Array.isArray(result) ? result : {};
  for (const { path, value } of changes) {
    const field = path.at(-1)!;
    let holder: Json | undefined = target;
    for (const key of path.slice(0, -1)) {
      const next = holder?.[key];
      if (!next || typeof next !== 'object') {
        holder = undefined;
        break;
      }
      holder = next as Json;
    }
    if (!holder) continue;
    if (value === undefined) delete holder[field];
    else holder[field] = value;
  }
  return target;
}
