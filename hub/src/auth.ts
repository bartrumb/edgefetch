/**
 * Who may call this hub: callers by `CALLER_TOKEN` / `MCP_TOKEN`, and nodes by a token of their own or the shared one.
 * The rules are in Go (`internal/hubrules`); this file hands them the request.
 */
import type { CallerKeyScope, LegacyCallerTokenKind } from './caller-keys';
import type { NodeTokenLookup } from './node-tokens';
import { askOnce } from './oauth/rules';
import { callCoreWasm } from './wasm-bridge';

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

export interface PresentedToken {
  token: string;
  /** Which of the secrets it is, -1 for none. */
  match: number;
  /** The public part of a caller key, empty for any other token. */
  keyPrefix: string;
  /** What a caller key must be allowed to do for this request. */
  keyScope: CallerKeyScope;
  /** Names the request in the record of uses. */
  route: string;
  legacyKind?: LegacyCallerTokenKind;
  principal?: string;
  previousUsed?: boolean;
  wwwAuthenticate?: string;
  scopeDeniedAuthenticate?: string;
}

/** The token a caller presents, compared with the secrets of the hub. */
export function matchCallerToken(
  request: Request,
  ...secrets: Array<string | undefined>
): PresentedToken {
  return inspectCallerToken(request, secrets);
}

export function inspectCallerToken(
  request: Request,
  secrets: ReadonlyArray<string | undefined>,
  opts?: { origin?: string; scopeOverride?: CallerKeyScope },
): PresentedToken {
  return callCoreWasm<PresentedToken>('caller_token', {
    method: request.method,
    path: URL.canParse(request.url) ? new URL(request.url).pathname : '',
    authorization: request.headers.get('authorization') ?? '',
    apiKey: request.headers.get('x-api-key') ?? '',
    ...(opts?.origin ? { origin: opts.origin } : {}),
    ...(opts?.scopeOverride ? { scopeOverride: opts.scopeOverride } : {}),
    secrets: secrets.map((s) => s ?? ''),
  });
}

export function callerToken(request: Request): string | null {
  return matchCallerToken(request).token || null;
}

/** Whether one of the secrets is long enough to let somebody in. */
export function hasUsableSecret(...secrets: Array<string | undefined>): boolean {
  return askOnce<{ usable: boolean }>('usable_secret', secrets.map((s) => s ?? '')).usable;
}

export function isValidSecretMatch(presented: string | null | undefined, ...secrets: Array<string | undefined>): boolean {
  if (!presented) return false;
  return callCoreWasm<{ match: number }>('match_secret', { presented, secrets: secrets.map((s) => s ?? '') }).match >= 0;
}

export function isCallerAuthorized(request: Request, token?: string, extraToken?: string): boolean {
  return matchCallerToken(request, token, extraToken).match >= 0;
}

export interface NodeAuth {
  token: string;
  siteHint: string;
  problems: string[] | null;
  decision: { ok: boolean; siteId?: string; reason?: string; needsLookup?: boolean };
  authLog?: boolean;
  tokenHint?: string;
  jobId?: string;
  jobNonce?: string;
  validJobHeaders?: boolean;
  verifiedIp?: string;
  selectedShard?: string;
}

let reportedSiteTokens: string | undefined;

/** Without `issued`, the answer may be that the store has to be asked first. */
export function readNodeAuth(
  request: Request,
  env: { AGENT_TOKEN?: string; AGENT_TOKENS?: string; EDGEFETCH_AGENT_AUTH_LOG?: string },
  issued?: NodeTokenLookup,
  shardNames?: string[],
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
      jobId: header('x-job-id'),
      jobNonce: header('x-job-nonce'),
      cfConnectingIp: header('cf-connecting-ip'),
      xForwardedFor: header('x-forwarded-for'),
      shardParam: url?.searchParams.get('shard') ?? '',
      ...(shardNames?.length ? { shards: shardNames } : {}),
    },
    siteTokens: env.AGENT_TOKENS ?? '',
    sharedToken: env.AGENT_TOKEN ?? '',
    authLogEnv: env.EDGEFETCH_AGENT_AUTH_LOG ?? '',
    issued: issued && { matchedSite: issued.matchedSite ?? '', hintHasToken: issued.hintHasToken },
  });
  if (auth.problems?.length && reportedSiteTokens !== env.AGENT_TOKENS) {
    reportedSiteTokens = env.AGENT_TOKENS;
    console.error(JSON.stringify({ msg: 'edgefetch.agent_tokens_invalid', problems: auth.problems }));
  }
  return auth;
}
