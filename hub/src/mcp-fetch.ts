/** The `fetch_url` and `fetch_batch` tools. Go decides what a node is asked for and how its results read (internal/fetchtool). */
import type { FetchTarget } from './agent-hub';
import { recordRobotsBypass, type McpExecuteFetchResult, type ToolArgs, type ToolOutcome } from './mcp-call';
import type { ToolCall } from './mcp-tools';
import { sanitizeStorageUserId } from './storage';
import { callCoreWasm } from './wasm-bridge';

type Item = Record<string, unknown>;

/** `fetchtool.Plan`. */
interface Plan {
  problem?: string;
  answer?: Item;
  isError?: boolean;
  target: FetchTarget;
  site?: string;
  /** How much of a page that failed Go gets to see. */
  errorPageChars: number;
  batch?: boolean;
  maxSeconds: number;
  requests: Item[];
  options: Item;
  includeBody: boolean;
  inlineChars: number;
  refused: Array<{ index: number; result: Item }>;
}

/** `fetchtool.Reply`. */
interface Finished {
  changes: Item[];
  summary?: Item;
  fields: Item;
  isError: boolean;
}

/** Addresses as the platform reads them, so that Go checks the host that a request would go to. */
function withParsedAddresses(args: ToolArgs): ToolArgs {
  const parse = (url: unknown) => (typeof url === 'string' ? (URL.parse(url.trim())?.href ?? url) : url);
  const urls = Array.isArray(args.urls)
    ? args.urls.map((entry: unknown) =>
        entry && typeof entry === 'object' && !Array.isArray(entry) ? { ...entry, url: parse((entry as Item).url) } : parse(entry),
      )
    : args.urls;
  return { ...args, url: parse(args.url), urls };
}

export async function fetchPages(call: ToolCall): Promise<ToolOutcome> {
  const startedAtMs = Date.now();
  const { args, principal, userId, deps } = call;
  const plan = callCoreWasm<Plan>('fetch_plan', {
    batch: call.name === 'fetch_batch',
    args: withParsedAddresses(args),
    caller: userId || principal,
    selfHost: deps.selfHost ?? '',
    private: sanitizeStorageUserId(userId) !== 'owner',
    nowMs: Date.now(),
  });
  if (plan.problem) return { failed: true, text: plan.problem };
  if (plan.answer) {
    const durationMs = typeof plan.answer.durationMs === 'number' ? plan.answer.durationMs : Math.max(0, Date.now() - startedAtMs);
    return { failed: plan.isError === true, body: { ...plan.answer, durationMs } };
  }

  const { target, site, maxSeconds, options, requests } = plan;
  const res = await deps.executeFetch({
    target,
    ...(site ? { site } : {}),
    body: JSON.stringify({ maxSeconds, options, requests }),
    principal,
    userId,
    ...(plan.includeBody ? {} : { hydrateInline: false }),
  });
  return fetchReply(plan, res, startedAtMs);
}

function fetchReply(plan: Plan, res: McpExecuteFetchResult, startedAtMs: number): ToolOutcome {
  const timings = res.stageTimingsMs ? { stageTimingsMs: res.stageTimingsMs } : {};
  const hubDurationMs =
    typeof res.stageTimingsMs?.totalHubMs === 'number' ? res.stageTimingsMs.totalHubMs : Math.max(0, Date.now() - startedAtMs);
  let reply: Item;
  try {
    reply = JSON.parse(res.bodyText) as Item;
  } catch {
    const raw = res.bodyText.slice(0, plan.inlineChars);
    const fallback = callCoreWasm<Finished>('fetch_finish', { plan, status: res.status, via: res.via, rawFallback: true });
    return { failed: fallback.isError, body: { ...fallback.fields, ...timings, durationMs: hubDurationMs, raw } };
  }
  const results = Array.isArray(reply.results) ? (reply.results as Item[]) : [];
  const shown = plan.errorPageChars;
  const { changes, summary, fields, isError } = callCoreWasm<Finished>('fetch_finish', {
    plan,
    status: res.status,
    results: results.map((item) => forGo(item, shown)),
    summary: reply.summary,
    nowMs: Date.now(),
  });
  if (Array.isArray(reply.results)) {
    const all = results.map((item, i) => changed(item, changes[i]!, shown));
    for (const { index, result } of plan.refused) all.splice(index, 0, result); // in ascending order
    reply.results = all;
    if (!plan.batch && all.length === 1 && all[0]?.nextCall !== undefined) {
      fields.nextCall = all[0].nextCall;
    }
  }
  if (!reply.trace) recordRobotsBypass(results.flatMap((item) => item.trace ?? []));
  const topDurationMs = Math.max(typeof reply.durationMs === 'number' ? reply.durationMs : 0, hubDurationMs);
  return {
    failed: isError,
    body: { ...fields, via: res.via, ...timings, ...reply, durationMs: topDurationMs, ...(summary ? { summary } : {}) },
  };
}

/** A result with no more of its body than Go needs; a call into the engine takes 4 MiB at most. */
function forGo({ trace: _, ...item }: Item, shown: number): Item {
  const body = typeof item.body === 'string' ? item.body : '';
  // WASM 4 MiB boundary guard: Go only inspects `body` on non-ok or 403 items, so omit ok-page bodies on batches.
  const needsBody = item.outcome !== 'ok' || item.status === 403;
  return {
    ...item,
    bodyLength: body.length,
    body: needsBody && item.bodyEncoding !== 'base64' ? body.slice(0, shown) : '',
  };
}

/** Sets the fields that Go changed; null removes one. A new body replaces the part that Go saw. */
function changed(item: Item, changes: Item, shown: number): Item {
  const out: Item = { ...item, ...changes };
  if (typeof changes.body === 'string') out.body = changes.body + (item.body as string).slice(shown);
  for (const [field, value] of Object.entries(out)) if (value === null) delete out[field];
  if (typeof changes.nextOffset === 'number' && typeof out.body === 'string') {
    // Not between the two halves of a character.
    const end = /[\ud800-\udbff]/.test(out.body.charAt(changes.nextOffset - 1)) ? changes.nextOffset - 1 : changes.nextOffset;
    out.body = out.body.slice(0, end);
    out.nextOffset = (out.body as string).length;
    if (out.nextCall && typeof out.nextCall === 'object') {
      const nextCall = out.nextCall as { arguments?: Record<string, unknown> };
      if (nextCall.arguments && typeof nextCall.arguments.offset === 'number') {
        nextCall.arguments = { ...nextCall.arguments, offset: out.nextOffset };
      }
    }
  }
  return out;
}
