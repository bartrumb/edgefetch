/**
 * Signs a member in to another MCP server with OAuth 2.1 and PKCE: finds the server's sign-in host, sends the member
 * there, and stores the tokens it gives. The rules are in Go (`internal/mcpfed`). This file makes the requests, with
 * WebCrypto and the vault store.
 */
import { base64ToBytes, bytesToBase64Url, readTextCapped, sha256Base64Url } from './bytes';
import { asciiUrl } from './mcp-registry';
import { INITIALIZE_RPC } from './mcp-remote';
import {
  MCP_OAUTH_STATE_TTL_MS,
  type MaskedAuthSummary,
  type McpVaultStore,
  openWithVaultKeyAead,
  type PendingMcpOAuthStateRow,
  sealVaultCredentials,
  sealWithVaultKeyAead,
  type StoredMcpServerRow,
  validateVaultMasterKey,
  type VaultSecretPayload,
} from './mcp-vault';
import { getActiveRequestTracer, type RequestTracer } from './otel';
import { callCoreWasm } from './wasm-bridge';

const MAX_METADATA_BYTES = 256 * 1024;
const REQUEST_TIMEOUT_MS = 10_000;

/** `mcpfed.SignInRefusal` */
interface SignInRefusal {
  status: number;
  error: string;
  message: string;
  authOrigin?: string;
  connectorOrigin?: string;
}

type OAuthFailure = { ok: false } & SignInRefusal;

/** Ends the sign-in. Whoever asked for it gets `reply`. */
class Refused extends Error {
  readonly reply: OAuthFailure;
  constructor(refusal: SignInRefusal) {
    super(refusal.message);
    this.reply = { ok: false, ...refusal };
  }
}

/** Asks Go for the next step. Throws when Go ends the sign-in. */
function nextStep<T>(op: string, input: object): T {
  const { refusal, ...step } = callCoreWasm<{ refusal?: SignInRefusal | null }>(op, input);
  if (refusal) throw new Refused(refusal);
  return step as T;
}

function checkVaultKey(vaultMasterKey: string | undefined): string {
  const check = validateVaultMasterKey(vaultMasterKey);
  if (!check.ok) throw new Refused(check);
  return check.key;
}

/** Runs one half of the sign-in, and records its outcome in the trace. */
async function runPhase<T extends object>(
  phase: 'start' | 'callback',
  slug: string | undefined,
  tracer: RequestTracer | undefined,
  run: () => Promise<T>,
  slugOf: (result: T) => string,
): Promise<({ ok: true } & T) | OAuthFailure> {
  const settle = async (): Promise<({ ok: true } & T) | OAuthFailure> => {
    try {
      return { ok: true, ...(await run()) };
    } catch (err) {
      if (err instanceof Refused) return err.reply;
      throw err;
    }
  };
  const active = getActiveRequestTracer(tracer);
  if (!active) return settle();
  const attributes = { 'mcp.oauth.phase': phase, ...(slug ? { 'mcp.server.slug': slug } : {}) };
  return active.withSpan('edgefetch.mcp.oauth', { kind: 1, attributes }, async (span) => {
    const result = await settle();
    span.setAttribute('http.response.status_code', result.ok ? 200 : result.status);
    if (result.ok) {
      span.setAttribute('mcp.server.slug', slugOf(result));
    } else {
      span.setAttribute('edgefetch.outcome', result.error);
      span.setStatus(false, result.error);
    }
    return result;
  });
}

/** `mcpfed.TokenAnswer`: what a sign-in host answered. Go reads the body. */
interface HostAnswer {
  status: number;
  body: string;
}

/** One request to an address that Go checked. Redirects are refused. */
async function ask(url: string, fetchFn: typeof fetch, init: RequestInit, timeoutMs = REQUEST_TIMEOUT_MS): Promise<HostAnswer> {
  const signal = AbortSignal.timeout(timeoutMs);
  const response = await fetchFn(url, { ...init, redirect: 'manual', signal });
  if (response.status >= 300 && response.status < 400) {
    await response.body?.cancel().catch(() => undefined);
    throw new Error(`Disallowed redirect HTTP ${response.status} from ${new URL(url).hostname}`);
  }
  return { status: response.status, body: await readTextCapped(response, MAX_METADATA_BYTES) };
}

/** Sends a form that asks for tokens. */
export function askForTokens(request: TokenRequest, fetchFn: typeof fetch, timeoutMs?: number): Promise<HostAnswer> {
  const headers = { 'content-type': 'application/x-www-form-urlencoded', accept: 'application/json' };
  return ask(request.url, fetchFn, { method: 'POST', headers, body: request.form }, timeoutMs);
}

/** `mcpfed.TokenRequest` */
export interface TokenRequest {
  url: string;
  form: string;
  oauth: VaultSecretPayload['oauth'];
}

export interface DiscoveredRemoteOAuthMetadata {
  supported: boolean;
  requiresAuthOriginConfirmation?: boolean;
  error?: 'cross_origin_auth_confirmation_required' | 'community_mcp_vault_blocked';
  message?: string;
  authOrigin?: string;
  connectorOrigin?: string;
  resource?: string;
  issuer?: string;
  authorizationEndpoint?: string;
  tokenEndpoint?: string;
  registrationEndpoint?: string;
  scopesSupported?: string[];
  codeChallengeMethods?: string[];
}

interface ProbeParams {
  remoteUrl: string;
  confirmedAuthOrigin?: string;
  fetchFn?: typeof fetch;
  selfHost?: string;
  tracer?: RequestTracer;
}

/** `mcpfed.OAuthPRMCheckResult`: what a server says about itself, and the host that signs its users in. */
interface SignInSource {
  valid: boolean;
  requiresAuthOriginConfirmation?: boolean;
  error?: DiscoveredRemoteOAuthMetadata['error'];
  message?: string;
  authOrigin?: string;
  connectorOrigin?: string;
  asCandidates?: string[];
}

interface ProbePlan {
  ok: boolean;
  error?: DiscoveredRemoteOAuthMetadata['error'];
  reason?: string;
  normalizedRemote: string;
  connectorOrigin: string;
  prCandidates: string[];
  fallback: SignInSource;
}

/** Where a server signs its users in, from the metadata it publishes (RFC 9728, then RFC 8414). */
export async function probeRemoteMcpOAuthMetadata(params: ProbeParams): Promise<DiscoveredRemoteOAuthMetadata> {
  const active = getActiveRequestTracer(params.tracer);
  if (!active) return findSignInHost(params);
  const attributes = { 'url.full': params.remoteUrl };
  return active.withSpan('edgefetch.mcp.oauth_probe', { kind: 3, attributes }, async (span) => {
    const result = await findSignInHost(params);
    span.setAttribute('mcp.oauth.supported', Boolean(result.supported));
    if (result.error) span.setAttribute('edgefetch.outcome', result.error);
    return result;
  });
}

async function findSignInHost(params: ProbeParams): Promise<DiscoveredRemoteOAuthMetadata> {
  const { remoteUrl, confirmedAuthOrigin = '', selfHost = '' } = params;
  const fetchFn = params.fetchFn ?? fetch;
  const { plan } = callCoreWasm<{ plan: ProbePlan }>('mcp_oauth_probe', { remoteUrl, confirmedAuthOrigin, selfHost });
  if (!plan.ok) return { supported: false, ...(plan.error ? { error: plan.error, message: plan.reason } : {}) };

  // A 404 or a network error means "not published there", so the next address is tried.
  const getMetadata = async (url: string): Promise<string | null> => {
    const found = await ask(url, fetchFn, { method: 'GET', headers: { accept: 'application/json' } }).catch(() => null);
    return found?.status === 200 ? found.body : null;
  };

  let source = plan.fallback;
  const hint = await challengeHint(plan.normalizedRemote, fetchFn, selfHost);
  if (hint.refusal) return { supported: false, error: 'community_mcp_vault_blocked', message: hint.refusal.message };
  for (const url of new Set([...(hint.url ? [hint.url] : []), ...plan.prCandidates])) {
    const body = await getMetadata(url);
    if (body === null) continue;
    source = callCoreWasm<{ source: SignInSource }>('mcp_oauth_resource_metadata', {
      body,
      remoteUrl: plan.normalizedRemote,
      confirmedAuthOrigin,
      selfHost,
    }).source;
    break;
  }
  if (!source.valid) {
    const { requiresAuthOriginConfirmation, error, message, authOrigin, connectorOrigin } = source;
    return {
      supported: false,
      ...(error ? { error } : {}),
      ...(message ? { message } : {}),
      ...(requiresAuthOriginConfirmation ? { requiresAuthOriginConfirmation, authOrigin, connectorOrigin } : {}),
    };
  }

  for (const url of source.asCandidates ?? []) {
    const body = await getMetadata(url);
    if (body === null) continue;
    const { meta, abort } = callCoreWasm<{ meta: DiscoveredRemoteOAuthMetadata; abort: boolean }>('mcp_oauth_host_metadata', {
      body,
      source,
      connectorOrigin: plan.connectorOrigin,
      selfHost,
    });
    if (meta.supported || abort) return meta;
  }
  return { supported: false };
}

/** The metadata address in the server's own 401 answer. Empty when it gives none. */
async function challengeHint(remoteUrl: string, fetchFn: typeof fetch, selfHost: string): Promise<{ url: string; refusal?: SignInRefusal | null }> {
  const knock = async (init: RequestInit): Promise<Response> => {
    const signal = AbortSignal.timeout(REQUEST_TIMEOUT_MS);
    const response = await fetchFn(remoteUrl, { ...init, redirect: 'manual', signal });
    await response.body?.cancel().catch(() => undefined);
    return response;
  };
  const accept = 'application/json, text/event-stream';
  let response: Response;
  try {
    response = await knock({ method: 'GET', headers: { accept } });
    if (response.status === 405) {
      const body = JSON.stringify({ jsonrpc: '2.0', ...INITIALIZE_RPC });
      response = await knock({ method: 'POST', headers: { 'content-type': 'application/json', accept }, body });
    }
  } catch {
    return { url: '' };
  }
  const challenge = response.headers.get('www-authenticate');
  if (response.status !== 401 || !challenge) return { url: '' };
  return callCoreWasm('mcp_oauth_hint', { challenge, selfHost });
}

interface StartParams {
  userId: string;
  sessionCsrf: string;
  hubOrigin: string;
  remoteUrl: string;
  confirmedAuthOrigin?: string;
  slug?: string;
  name?: string;
  transport?: 'streamable-http' | 'sse';
  domains?: string[];
  autoRouteScrape?: boolean;
  clientId?: string;
  clientSecret?: string;
  scope?: string;
  trustTier?: unknown;
  untrusted?: unknown;
  source?: unknown;
  vaultMasterKey: string | undefined;
  vaultStore: McpVaultStore;
  fetchFn?: typeof fetch;
  selfHost?: string;
  now?: number;
  tracer?: RequestTracer;
}

interface StartedSignIn {
  authorizationUrl: string;
  bindCookieValue: string;
  slug: string;
}

/** First half: where to send the member, and the cookie that ties the answer to their session. */
export function startDownstreamMcpOAuth(params: StartParams): Promise<({ ok: true } & StartedSignIn) | OAuthFailure> {
  return runPhase('start', params.slug, params.tracer, () => startSignIn(params), (started) => started.slug);
}

/** `mcpfed.SignInConnector`: the server to connect, checked. */
type SignInConnector = Pick<
  PendingMcpOAuthStateRow,
  'slug' | 'name' | 'remoteUrl' | 'remoteOrigin' | 'transport' | 'domains' | 'autoRouteScrape' | 'confirmedAuthOrigin'
>;

async function startSignIn(params: StartParams): Promise<StartedSignIn> {
  const { selfHost, clientId, clientSecret, userId } = params;
  const fetchFn = params.fetchFn ?? fetch;
  const { connector } = nextStep<{ connector: SignInConnector }>('mcp_oauth_check', {
    slug: params.slug,
    name: params.name,
    remoteUrl: asciiUrl(params.remoteUrl.trim()),
    trustTier: params.trustTier,
    untrusted: params.untrusted,
    source: params.source,
    confirmedAuthOrigin: params.confirmedAuthOrigin,
    domains: params.domains ?? null,
    autoRouteScrape: params.autoRouteScrape === true,
    transport: params.transport,
    selfHost,
  });
  const key = checkVaultKey(params.vaultMasterKey);
  const { remoteUrl, remoteOrigin, confirmedAuthOrigin = '' } = connector;

  const host = await probeRemoteMcpOAuthMetadata({ remoteUrl, confirmedAuthOrigin, fetchFn, selfHost });
  const choose = (registered: HostAnswer | null) =>
    nextStep<{ redirectUri: string; client?: { id: string; secret: string }; registration?: object }>('mcp_oauth_client', {
      host,
      remoteOrigin,
      hubOrigin: params.hubOrigin,
      clientId,
      clientSecret,
      registered,
    });
  let { redirectUri, client, registration } = choose(null);
  if (registration) {
    const answer = await ask(host.registrationEndpoint!, fetchFn, {
      method: 'POST',
      headers: { 'content-type': 'application/json', accept: 'application/json' },
      body: JSON.stringify(registration),
    }).catch(() => ({ status: 0, body: '' }));
    ({ client } = choose(answer));
  }

  const codeVerifier = bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)));
  const state = bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)));
  const { authorizationUrl, ...secret } = callCoreWasm<{ authorizationUrl: string; hkdfInfo: string; aad: string; plaintext: string }>(
    'mcp_vault_prepare_oauth_pkce_init',
    {
      userId,
      remoteOrigin,
      authorizationEndpoint: host.authorizationEndpoint,
      tokenEndpoint: host.tokenEndpoint,
      clientId: client!.id,
      clientSecret: client!.secret,
      redirectUri,
      scope: params.scope ?? '',
      scopesSupported: host.scopesSupported ?? [],
      resource: host.resource ?? remoteUrl,
      confirmedAuthOrigin,
      issuer: host.issuer ?? '',
      codeVerifier,
      codeChallenge: await sha256Base64Url(codeVerifier),
      state,
    },
  );
  const sealed = await sealWithVaultKeyAead({ ...secret, cleanKey: key });
  await params.vaultStore.putOAuthState({
    stateHash: await sha256Base64Url(state),
    userId,
    ...connector,
    encryptedPkceBlob: `pkce2.${sealed.saltB64}.${sealed.ivB64}.${sealed.ctB64}`,
    expiresAt: (params.now ?? Date.now()) + MCP_OAUTH_STATE_TTL_MS,
  });
  return { authorizationUrl, bindCookieValue: await signBinding(key, userId, state, params.sessionCsrf), slug: connector.slug };
}

interface CallbackParams {
  userId: string;
  sessionCsrf: string;
  bindCookieHeader: string | null;
  code: string;
  state: string;
  iss?: string | null;
  vaultMasterKey: string | undefined;
  vaultStore: McpVaultStore;
  fetchFn?: typeof fetch;
  selfHost?: string;
  now?: number;
  tracer?: RequestTracer;
}

/** Second half: checks the answer, trades its code for tokens, and stores the connector. */
export function completeDownstreamMcpOAuthCallback(
  params: CallbackParams,
): Promise<{ ok: true; server: StoredMcpServerRow } | OAuthFailure> {
  return runPhase('callback', undefined, params.tracer, () => finishSignIn(params), (done) => done.server.slug);
}

async function finishSignIn(params: CallbackParams): Promise<{ server: StoredMcpServerRow }> {
  const { userId, code, state } = params;
  const key = checkVaultKey(params.vaultMasterKey);
  const now = params.now ?? Date.now();
  // The state is used up only by the session that began the sign-in.
  const isBound = Boolean(code && state) && (await bindingMatches(params.bindCookieHeader, key, userId, state, params.sessionCsrf));
  const pending = isBound ? await params.vaultStore.consumeOAuthState(await sha256Base64Url(state), userId, now) : null;
  const { request } = nextStep<{ request: TokenRequest }>('mcp_oauth_exchange', {
    code,
    state,
    iss: params.iss ?? '',
    isBound,
    pending,
    started: pending ? await openStartedSignIn(pending, userId, key) : '',
    selfHost: params.selfHost,
  });
  const answer = await askForTokens(request, params.fetchFn ?? fetch).catch((err: unknown) => {
    const message = err instanceof Error ? err.message : 'Downstream OAuth token exchange failed';
    throw new Refused({ status: 502, error: 'token_exchange_failed', message });
  });
  const { remoteUrl, remoteOrigin } = pending!;
  const issued = nextStep<IssuedSecret>('mcp_oauth_exchanged', { ...answer, oauth: request.oauth, remoteUrl, remoteOrigin, nowMs: now });
  return { server: await storeConnector(params, pending!, now, issued) };
}

/** The credentials that came of a sign-in or a renewal, for the vault. */
export interface IssuedSecret {
  secret: VaultSecretPayload;
  authSummary: MaskedAuthSummary;
}

/** Opens what the first half sealed for the second. Empty when it cannot be opened. */
async function openStartedSignIn(pending: PendingMcpOAuthStateRow, userId: string, cleanKey: string): Promise<string> {
  const envelope = callCoreWasm<{ ok: boolean; hkdfInfo: string; aad: string; saltB64: string; ivB64: string; ctB64: string }>(
    'mcp_vault_prepare_pkce_unseal',
    { userId, remoteOrigin: pending.remoteOrigin, ciphertext: pending.encryptedPkceBlob },
  );
  return envelope.ok ? ((await openWithVaultKeyAead({ ...envelope, cleanKey })) ?? '') : '';
}

async function storeConnector(
  params: CallbackParams,
  pending: PendingMcpOAuthStateRow,
  now: number,
  { secret, authSummary }: IssuedSecret,
): Promise<StoredMcpServerRow> {
  const { userId, vaultStore } = params;
  const { slug, name, remoteUrl, remoteOrigin, transport, domains } = pending;
  const existing = await vaultStore.getServer(userId, slug);
  const id = existing?.id ?? `mcp_${crypto.randomUUID().replace(/-/g, '').slice(0, 20)}`;
  const sealed = await sealVaultCredentials({
    vaultMasterKey: params.vaultMasterKey,
    userId,
    remoteOrigin,
    id,
    slug,
    authType: 'oauth2',
    payload: secret,
  });
  if (!sealed.ok) throw new Refused(sealed);
  const row: StoredMcpServerRow = {
    id,
    userId,
    slug,
    name,
    remoteUrl,
    remoteOrigin,
    transport,
    authType: 'oauth2',
    encryptedCredentials: sealed.ciphertext,
    secretVersion: sealed.secretVersion,
    authSummary,
    domains,
    autoRouteScrape: Boolean(pending.autoRouteScrape),
    cachedTools: existing?.cachedTools ?? [],
    toolCount: existing?.toolCount ?? 0,
    enabled: true,
    lastVerifiedAt: now,
    lastError: null,
    createdAt: existing?.createdAt ?? now,
    updatedAt: now,
  };
  await vaultStore.upsertServer(row);
  return row;
}

/** The HMAC that ties a sign-in to the session that began it. Go lays out its key and message. */
async function bindingMac(vaultMasterKey: string, userId: string, state: string, sessionCsrf: string, use: 'sign' | 'verify') {
  const { macKey, macMessage } = callCoreWasm<{ macKey: string; macMessage: string }>('mcp_vault_prepare_oauth_bind', {
    vaultMasterKey,
    userId,
    state,
    sessionCsrf,
  });
  const encoder = new TextEncoder();
  const key = await crypto.subtle.importKey('raw', encoder.encode(macKey), { name: 'HMAC', hash: 'SHA-256' }, false, [use]);
  return { key, message: encoder.encode(macMessage) };
}

async function signBinding(vaultMasterKey: string, userId: string, state: string, sessionCsrf: string): Promise<string> {
  const { key, message } = await bindingMac(vaultMasterKey, userId, state, sessionCsrf, 'sign');
  return bytesToBase64Url(await crypto.subtle.sign('HMAC', key, message));
}

async function bindingMatches(
  cookie: string | null,
  vaultMasterKey: string,
  userId: string,
  state: string,
  sessionCsrf: string,
): Promise<boolean> {
  if (!cookie || !/^[A-Za-z0-9_-]{43}$/.test(cookie)) return false;
  const { key, message } = await bindingMac(vaultMasterKey, userId, state, sessionCsrf, 'verify');
  return crypto.subtle.verify('HMAC', key, base64ToBytes(cookie), message);
}
