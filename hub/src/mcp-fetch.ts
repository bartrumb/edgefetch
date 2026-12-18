/** The `fetch_url` and `fetch_batch` tools. Go decides what a node is asked for and how its results read (internal/fetchtool). */
import type { FetchTarget } from './agent-hub';
import { SITE_ID_PATTERN } from './auth';
import {
  hubUnavailable,
  jsonReply,
  recordRobotsBypass,
  textReply,
  type McpExecuteFetchResult,
  type ToolArgs,
  type ToolCall,
  type ToolReply,
} from './mcp-call';
import { sanitizeStorageUserId } from './storage';
import { callCoreWasm } from './wasm-bridge';

type Item = Record<string, unknown>;

/** `fetchtool.Plan`. */
interface Plan {
  problem?: string;
  answer?: Item;
  isError?: boolean;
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

/** The fields of a result that `fetchtool.Result` has. */
const RESULT_FIELDS = [
  'id', 'url', 'finalUrl', 'kind', 'outcome', 'blockedReason', 'problem', 'status', 'contentType', 'headers', 'paymentHeaders',
  'waf', 'retryAfter', 'truncated', 'bodyOmitted', 'artifact', 'artifactSet',
];

/** How much of the pages that failed Go gets to see; a call into it takes 4 MiB at most. */
const ERROR_PAGE_CHARS = 64 * 1024;
const BATCH_ERROR_PAGE_CHARS = 16 * 1024;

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

export async function fetchPages(call: ToolCall): Promise<ToolReply> {
  const { args, principal, userId, deps } = call;
  const givenTarget = typeof args.target === 'string' ? args.target.trim().toLowerCase() : deps.defaultTarget;
  const target = (givenTarget === 'container' ? 'auto' : givenTarget) as FetchTarget;
  if (!deps.allowedTargets.includes(target)) {
    return textReply(`Unsupported target '${target}' (allowed: ${deps.allowedTargets.join(', ')})`, true);
  }
  const site = typeof args.site === 'string' ? args.site.trim().toLowerCase() : '';
  if (site && !SITE_ID_PATTERN.test(site)) return textReply(`Invalid site ID '${site}'`, true);

  const plan = callCoreWasm<Plan>('fetch_plan', {
    batch: call.name === 'fetch_batch',
    args: withParsedAddresses(args),
    caller: userId || principal,
    selfHost: deps.selfHost ?? '',
    private: sanitizeStorageUserId(userId) !== 'owner',
    nowMs: Date.now(),
  });
  if (plan.problem) return textReply(plan.problem, true);
  if (plan.answer) return jsonReply(plan.answer, plan.isError);

  const { maxSeconds, options, requests } = plan;
  let res: McpExecuteFetchResult;
  try {
    res = await deps.executeFetch({
      target,
      ...(site ? { site } : {}),
      body: JSON.stringify({ maxSeconds, options, requests }),
      principal,
      ...(plan.includeBody ? {} : { hydrateInline: false }),
    });
  } catch (e) {
    return hubUnavailable(e);
  }
  return fetchReply(plan, res);
}

function fetchReply(plan: Plan, res: McpExecuteFetchResult): ToolReply {
  const timings = res.stageTimingsMs ? { stageTimingsMs: res.stageTimingsMs } : {};
  let reply: Item;
  try {
    reply = JSON.parse(res.bodyText) as Item;
  } catch {
    return jsonReply({ via: res.via, httpStatus: res.status, ...timings, raw: res.bodyText.slice(0, plan.inlineChars) }, res.status >= 400);
  }
  const results = Array.isArray(reply.results) ? (reply.results as Item[]) : [];
  const shown = plan.requests.length > 1 ? BATCH_ERROR_PAGE_CHARS : ERROR_PAGE_CHARS;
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
  }
  recordRobotsBypass(reply.trace ?? results.flatMap((item) => item.trace ?? []));
  return jsonReply({ ...fields, via: res.via, ...timings, ...reply, ...(summary ? { summary } : {}) }, isError);
}

function forGo(item: Item, shown: number): Item {
  const body = typeof item.body === 'string' ? item.body : '';
  const failed = item.outcome !== 'ok' || item.status === 403;
  return {
    ...Object.fromEntries(RESULT_FIELDS.map((field) => [field, item[field]])),
    bodyLength: body.length,
    body: failed && item.bodyEncoding !== 'base64' ? body.slice(0, shown) : '',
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
  }
  return out;
}
