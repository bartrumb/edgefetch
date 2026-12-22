import { readNodeAuth } from '../../src/auth.ts';

export type AgentAuthResult = { ok: true; siteId: string } | { ok: false; reason?: string };

/** The node gate without the store of dashboard tokens. */
export function authorizeAgent(request: Request, env: { AGENT_TOKEN?: string; AGENT_TOKENS?: string }): AgentAuthResult {
  const { decision } = readNodeAuth(request, env, { matchedSite: null, hintHasToken: false });
  return decision.ok ? { ok: true, siteId: decision.siteId ?? '' } : { ok: false, reason: decision.reason };
}
