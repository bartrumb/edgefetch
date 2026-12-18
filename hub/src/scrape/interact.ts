/** `POST /v1/interact` and MCP `interact`: one browser turn on a node, with caller-bound sessions. */

import { getActiveRequestTracer, type RequestTracer } from '../otel';
import {
  buildInteractFailureReply,
  buildInteractReply,
  compareWithLastTurn,
  describeActionResults,
  readInteractPage,
  replyFromYouTubePage,
} from './interact-reply';
import {
  buildInteractCall,
  parseInteractRequest,
  normalizeInteractPrincipal,
  signReturnedSession,
  type InteractCallParams,
} from './interact-request';
import type { ScrapeReply } from './types';

/**
 * Executes `POST /v1/interact` + MCP `interact` (`firecrawl_interact` parity) against a `browser-v1` worker
 * node. Composite `<siteId>.<efsess_id>[.<hmac32>]` tokens ensure follow-up turns route back to the exact node holding
 * the tab AND prevent cross-caller session hijacking on multi-client OAuth Hubs.
 */
export async function executeInteractCall(params: InteractCallParams): Promise<ScrapeReply> {
  const activeTracer = getActiveRequestTracer(params.tracer);
  const onNode = await params.executeHubFetch.askNode?.({
    path: '/v1/interact', payload: params.payload, userId: params.userId, selfHost: params.selfHost, env: params.env,
    principal: normalizeInteractPrincipal(params.principal, params.source),
  });
  if (onNode) return onNode;
  const runInteract = () => interactSteps(params, activeTracer);
  return activeTracer ? activeTracer.run(runInteract) : runInteract();
}

async function interactSteps(params: InteractCallParams, activeTracer: RequestTracer | null): Promise<ScrapeReply> {
  const request = await parseInteractRequest(params, activeTracer);
  if (request.reply) return request.reply;
  const { executeHubFetch, pinnedSite, source, interactRetention, interactShouldIngest, privInteractField } = request;

  const call = buildInteractCall(request);

  const fetchRes = await executeHubFetch('agent', JSON.stringify(call), pinnedSite, source, interactRetention, interactShouldIngest);
  if (fetchRes.status !== 200) {
    let errJson: Record<string, unknown> = { ok: false, error: 'interact_failed' };
    try {
      errJson = { ok: false, ...(JSON.parse(fetchRes.bodyText) as Record<string, unknown>) };
    } catch {
      // ignore
    }
    return { status: fetchRes.status, via: fetchRes.via, body: { ...errJson, ...privInteractField } };
  }

  const parsed = JSON.parse(fetchRes.bodyText) as { results?: Array<Record<string, unknown>> };
  const item = parsed.results?.[0] ?? {};

  if (item.outcome !== 'ok') {
    const youTubeReply = await replyFromYouTubePage(request, item);
    if (youTubeReply) return youTubeReply;

    return await buildInteractFailureReply(request, activeTracer, fetchRes, item);
  }

  const { actualSite, returnedAgentSid, publicSessionId } = await signReturnedSession(request, activeTracer, fetchRes, item);

  const result = readInteractPage(request, item);
  const { interactWarnings, actionResults } = describeActionResults(request, item);

  await compareWithLastTurn(request, item, result, interactWarnings, actualSite, returnedAgentSid);

  return await buildInteractReply(
    request,
    activeTracer,
    fetchRes,
    item,
    result,
    actionResults,
    interactWarnings,
    publicSessionId,
  );
}
