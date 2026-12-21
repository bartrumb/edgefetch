import { type AgentAuthResult, readNodeAuth, toAgentAuthResult } from '../../src/auth.ts';

/** The node gate without the store of dashboard tokens. */
export function authorizeAgent(request: Request, env: { AGENT_TOKEN?: string; AGENT_TOKENS?: string }): AgentAuthResult {
  return toAgentAuthResult(readNodeAuth(request, env, { matchedSite: null, hintHasToken: false }));
}
