/**
 * Who may call this hub: callers by `CALLER_TOKEN` / `MCP_TOKEN`, and nodes by a token of their own or the shared one.
 * The rules are in Go (`internal/hubrules`); this file hands them the request.
 */
import type { NodeTokenLookup } from './node-tokens';
import { callCoreWasm } from './wasm-bridge';

export const MIN_TOKEN_LENGTH = 24;
export const SITE_ID_PATTERN = /^[a-z0-9][a-z0-9_-]{0,31}$/;

/** Length-independent constant-time string comparison. */
export function sameBytes(a: string, b: string): boolean {
  const enc = new TextEncoder();
  const x = enc.encode(a);
  const y = enc.encode(b);
  let diff = x.length ^ y.length;
  const n = Math.max(x.length, y.length);
  for (let i = 0; i < n; i++) diff |= (x[i] ?? 0) ^ (y[i] ?? 0);
  return diff === 0;
}

/** The token a caller presents, and which of the secrets it is (-1 for none). */
export function matchCallerToken(request: Request, ...secrets: Array<string | undefined>): { token: string; match: number } {
  return callCoreWasm('caller_token', {
    authorization: request.headers.get('authorization') ?? '',
    apiKey: request.headers.get('x-api-key') ?? '',
    secrets: secrets.map((s) => s ?? ''),
  });
}

export function callerToken(request: Request): string | null {
  return matchCallerToken(request).token || null;
}

export function isValidSecretMatch(presented: string | null | undefined, ...secrets: Array<string | undefined>): boolean {
  if (!presented) return false;
  return callCoreWasm<{ match: number }>('match_secret', { presented, secrets: secrets.map((s) => s ?? '') }).match >= 0;
}

export function isCallerAuthorized(request: Request, token?: string, extraToken?: string): boolean {
  return matchCallerToken(request, token, extraToken).match >= 0;
}

export type AgentAuthResult = { ok: true; siteId: string } | { ok: false; reason?: string };

interface NodeAuth {
  token: string;
  siteHint: string;
  problems: string[] | null;
  decision: { ok: boolean; siteId?: string; reason?: string; needsLookup?: boolean };
}

let reportedSiteTokens: string | undefined;

/** Without `issued`, the answer may be that the store has to be asked first. */
export function readNodeAuth(
  request: Request,
  env: { AGENT_TOKEN?: string; AGENT_TOKENS?: string },
  issued?: NodeTokenLookup,
): NodeAuth {
  const url = URL.canParse(request.url) ? new URL(request.url) : null;
  const header = (name: string) => request.headers.get(name) ?? '';
  const auth = callCoreWasm<NodeAuth>('node_auth', {
    request: {
      method: request.method,
      path: url?.pathname ?? '',
      siteParam: url?.searchParams.get('site') ?? '',
      authorization: header('authorization'),
      agentToken: header('x-agent-token'),
      agentSite: header('x-agent-site'),
      upgrade: header('upgrade'),
      protocols: header('sec-websocket-protocol'),
    },
    siteTokens: env.AGENT_TOKENS ?? '',
    sharedToken: env.AGENT_TOKEN ?? '',
    issued: issued && { matchedSite: issued.matchedSite ?? '', hintHasToken: issued.hintHasToken },
  });
  if (auth.problems?.length && reportedSiteTokens !== env.AGENT_TOKENS) {
    reportedSiteTokens = env.AGENT_TOKENS;
    console.error(JSON.stringify({ msg: 'edgefetch.agent_tokens_invalid', problems: auth.problems }));
  }
  return auth;
}

export function toAgentAuthResult({ decision }: NodeAuth): AgentAuthResult {
  return decision.ok ? { ok: true, siteId: decision.siteId ?? '' } : { ok: false, reason: decision.reason };
}

/** The gate without the dashboard store. `reason` is for the log of the hub, never for the node. */
export function authorizeAgent(
  request: Request,
  env: { AGENT_TOKEN?: string; AGENT_TOKENS?: string },
  issued: NodeTokenLookup = { matchedSite: null, hintHasToken: false },
): AgentAuthResult {
  return toAgentAuthResult(readNodeAuth(request, env, issued));
}

export function extractAgentCredentials(request: Request): { token: string | null; siteHint: string } {
  const { token, siteHint } = readNodeAuth(request, {});
  return { token: token || null, siteHint };
}

/** What a log line may say about a refused token. Never the token itself. */
export function agentTokenHint(token: string | null): string {
  return token ? callCoreWasm<{ text: string }>('token_hint', { text: token }).text : 'none';
}
