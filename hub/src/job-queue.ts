// Waiting in line: for a turn at an origin host (`HostQueue`) and for a job slot on a node (`NodeSlots`). Both admit
// in arrival order and give up at the caller's deadline.
import type { AgentAttachment } from './agent-hub';
import { extractPrimaryHost } from './request-host';

/** An error that no other node can fix, so the call ends with it. */
export class PermanentJobError extends Error {
  override readonly name = 'PermanentJobError';

  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
  ) {
    super(message);
  }
}

/** One place in a line. `started` resolves when `start` is called. */
interface Turn {
  start: () => void;
  started: Promise<void>;
}

function newTurn(): Turn {
  let start!: () => void;
  const started = new Promise<void>((resolve) => {
    start = resolve;
  });
  return { start, started };
}

const MAX_TIMER_MS = 2 ** 31 - 1;

async function startedBefore(turn: Turn, deadlineAt: number | undefined, now: () => number, what: string): Promise<void> {
  if (deadlineAt === undefined) return turn.started;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<never>((_, reject) => {
    timer = setTimeout(
      () => reject(new PermanentJobError(504, 'timeout', `timed out waiting for ${what}`)),
      Math.min(MAX_TIMER_MS, Math.max(0, deadlineAt - now())),
    );
  });
  try {
    await Promise.race([turn.started, late]);
  } finally {
    clearTimeout(timer);
  }
  if (now() >= deadlineAt) throw new PermanentJobError(504, 'timeout', `request deadline expired while queued for ${what}`);
}

/** Calls in flight and waiting for one host, above which a new one is refused. */
export const MAX_HOST_QUEUE_DEPTH = 16;

/** Lets at most `limit` callers at a time work on one host; with a limit of 1 it is a lock. */
export class HostQueue {
  private readonly lines = new Map<string, { active: number; waiting: Turn[] }>();

  constructor(
    private readonly limit: number,
    private readonly now: () => number,
  ) {}

  /** Runs `fn` holding a turn on every host. Hosts are taken in sorted order, so overlapping sets never deadlock. */
  run<T>(hosts: string[], fn: () => Promise<T>, deadlineAt?: number): Promise<T> {
    const sorted = [...new Set(hosts.filter(Boolean))].sort();
    const runFrom = (i: number): Promise<T> =>
      i >= sorted.length ? fn() : this.runOne(sorted[i]!, () => runFrom(i + 1), deadlineAt);
    return runFrom(0);
  }

  private async runOne<T>(host: string, fn: () => Promise<T>, deadlineAt?: number): Promise<T> {
    const line = this.lines.get(host) ?? { active: 0, waiting: [] };
    if (line.active + line.waiting.length >= MAX_HOST_QUEUE_DEPTH) {
      throw new PermanentJobError(503, 'host_queue_full', `per-host queue depth (${MAX_HOST_QUEUE_DEPTH}) exceeded for ${host}`);
    }
    if (deadlineAt !== undefined && this.now() >= deadlineAt) {
      throw new PermanentJobError(504, 'timeout', `request deadline expired before its turn on ${host}`);
    }
    const turn = newTurn();
    line.waiting.push(turn);
    this.lines.set(host, line);
    this.admit(host, line);
    try {
      await startedBefore(turn, deadlineAt, this.now, `a turn on ${host}`);
      return await fn();
    } finally {
      const place = line.waiting.indexOf(turn);
      if (place >= 0) line.waiting.splice(place, 1);
      else line.active--;
      this.admit(host, line);
    }
  }

  private admit(host: string, line: { active: number; waiting: Turn[] }): void {
    while (line.active < this.limit && line.waiting.length > 0) {
      line.active++;
      line.waiting.shift()!.start();
    }
    if (line.active === 0) this.lines.delete(host);
  }
}

/** Hard cap on jobs one node runs at once, whatever it announces. Same as `agent.MaxJobsCeiling` in Go. */
export const MAX_NODE_JOBS = 4;

/** A node's announced job capacity is untrusted: anything but a positive whole number counts as not announced. */
export function sanitizeMaxJobs(raw: unknown): number | undefined {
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
export interface NodeJob {
  keys: string[];
  mayRender: boolean;
}

export type FetchRequestShape = { url?: unknown; [k: string]: unknown };

/** Mirrors `agent.ShapeOf`. */
export function nodeJobOf(requests: ReadonlyArray<FetchRequestShape | undefined>, att: AgentAttachment): NodeJob {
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

type NodeTurn = Turn & { job: NodeJob };

/**
 * The jobs of every node. A job is claimed when a node is chosen for it, so that other calls see the node as busy at
 * once, and takes a slot when it is sent.
 */
export class NodeSlots {
  private readonly claims = new Map<string, NodeJob[]>();
  private readonly slots = new Map<string, { capacity: number; running: NodeTurn[]; waiting: NodeTurn[] }>();

  constructor(private readonly now: () => number) {}

  claim(siteId: string, job: NodeJob): void {
    this.claims.set(siteId, [...(this.claims.get(siteId) ?? []), job]);
  }

  release(siteId: string, job: NodeJob): void {
    const left = (this.claims.get(siteId) ?? []).filter((j) => j !== job);
    if (left.length > 0) this.claims.set(siteId, left);
    else this.claims.delete(siteId);
  }

  /** True while any job is claimed, queued or in flight on this node. */
  isBusy(siteId: string): boolean {
    return this.claims.has(siteId) || this.slots.has(siteId);
  }

  /** Jobs claimed (in flight or queued) on this node, relative to its job capacity. */
  load(att: AgentAttachment): number {
    return (this.claims.get(att.siteId)?.length ?? 0) / jobCapacity(att);
  }

  /** Whether `job` would start right away on this node, next to the jobs already claimed there. */
  wouldStart(att: AgentAttachment, job: NodeJob): boolean {
    const { running, waiting } = startJobs([], this.claims.get(att.siteId) ?? [], (j) => j, jobCapacity(att));
    return canJoinNode(job, running, jobCapacity(att)) && !waiting.some((w) => sharesKey(w, job));
  }

  /** True when `job` has to wait before this node can take it. */
  mustWait(att: AgentAttachment, job: NodeJob): boolean {
    const slots = this.slots.get(att.siteId);
    if (!slots) return false;
    return (
      slots.waiting.some((w) => sharesKey(w.job, job)) ||
      !canJoinNode(job, slots.running.map((r) => r.job), jobCapacity(att))
    );
  }

  /**
   * Runs `fn` in one of the node's job slots, waiting in arrival order until the job may start there. The job's
   * own timer starts at send, so this wait never eats into it.
   */
  async run<T>(att: AgentAttachment, job: NodeJob, fn: () => Promise<T>, deadlineAt?: number): Promise<T> {
    const { siteId } = att;
    const slots = this.slots.get(siteId) ?? { capacity: 1, running: [], waiting: [] };
    this.slots.set(siteId, slots);
    slots.capacity = jobCapacity(att);
    const turn: NodeTurn = { job, ...newTurn() };
    slots.waiting.push(turn);
    this.startWaiting(siteId);
    try {
      await startedBefore(turn, deadlineAt, this.now, `worker node ${siteId}`);
      return await fn();
    } finally {
      slots.running = slots.running.filter((t) => t !== turn);
      slots.waiting = slots.waiting.filter((t) => t !== turn);
      this.startWaiting(siteId);
    }
  }

  /** Starts every waiting job that may start, in arrival order. Drops the node's record once nothing is left. */
  private startWaiting(siteId: string): void {
    const slots = this.slots.get(siteId);
    if (!slots) return;
    const next = startJobs(slots.running, slots.waiting, (t) => t.job, slots.capacity);
    const started = next.running.slice(slots.running.length);
    slots.running = next.running;
    slots.waiting = next.waiting;
    if (slots.running.length === 0 && slots.waiting.length === 0) this.slots.delete(siteId);
    for (const turn of started) turn.start();
  }
}
