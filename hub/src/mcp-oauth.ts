/**
 * Signs a member in to another MCP server with OAuth 2.1 and PKCE: finds the server's sign-in host, sends the member
 * there, and stores the tokens it gives. The rules for addresses and metadata are in Go (`internal/mcpfed`). This file
 * makes the requests, with WebCrypto and the vault store.
 */
import { base64ToBytes, bytesToBase64Url, readTextCapped, sha256Base64Url } from './bytes';
import {
  COMMUNITY_SERVER_REFUSAL,
  isCommunityMcpBlocked,
  isJsonDepthWithinLimit,
  isSafePublicHttpsUrl,
  serverRefusal,
  stripMcpSmugglingChars,
  validateConnectorDomains,
} from './mcp-registry';
import { INITIALIZE_RPC } from './mcp-remote';
import {
  buildMaskedAuthSummary,
  isValidMcpConnectorSlug,
  MCP_OAUTH_STATE_TTL_MS,
  type McpVaultStore,
  normalizeMcpConnectorSlug,
  openWithVaultKeyAead,
  type PendingMcpOAuthStateRow,
  sealVaultCredentials,
  sealWithVaultKeyAead,
  type StoredMcpServerRow,
  validateVaultMasterKey,
  type VaultSecretPayload,
} from './mcp-vault';
import { getActiveRequestTracer, type RequestTracer } from './otel';
import { sanitizeUrlForSpan } from './span-redaction';
import { callCoreWasm } from './wasm-bridge';

const MAX_METADATA_BYTES = 256 * 1024;
const REQUEST_TIMEOUT_MS = 10_000;

interface OAuthFailure {
  ok: false;
  status: number;
  error: string;
  message: string;
  authOrigin?: string;
  connectorOrigin?: string;
}

/** Ends the sign-in. Whoever asked for it gets `reply`. */
class Refused extends Error {
  readonly reply: OAuthFailure;
  constructor(status: number, error: string, message: string, more: Pick<OAuthFailure, 'authOrigin' | 'connectorOrigin'> = {}) {
    super(message);
    this.reply = { ok: false, status, error, message, ...more };
  }
}

const communityServer = () => new Refused(403, COMMUNITY_SERVER_REFUSAL.error, COMMUNITY_SERVER_REFUSAL.message);

function checkServer(server: Parameters<typeof serverRefusal>[0]): void {
  const refusal = serverRefusal(server);
  if (refusal) throw new Refused(403, refusal.error, refusal.message);
}

/** Refuses when any of the addresses belongs to a community directory. */
function checkAddresses(...addresses: Array<string | undefined>): void {
  for (const url of addresses) {
    if (url && isCommunityMcpBlocked({ remoteUrl: url, remoteOrigin: url })) throw communityServer();
  }
}

function checkVaultKey(vaultMasterKey: string | undefined): string {
  const check = validateVaultMasterKey(vaultMasterKey);
  if (!check.ok) throw new Refused(check.status, check.error, check.message);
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

/** One request to a sign-in host: public https only, no redirects, and a small JSON object back (or null). */
async function requestJson(
  url: string,
  fetchFn: typeof fetch,
  selfHost: string | undefined,
  init: RequestInit,
): Promise<{ status: number; json: Record<string, unknown> | null }> {
  const check = isSafePublicHttpsUrl(url, selfHost);
  if (!check.ok) throw new Error(check.reason);
  const response = await fetchFn(check.normalized, {
    ...init,
    redirect: 'manual',
    signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
  });
  if (response.status >= 300 && response.status < 400) {
    await response.body?.cancel().catch(() => undefined);
    throw new Error(`Disallowed redirect HTTP ${response.status} from ${check.url.hostname}`);
  }
  const body = (await readTextCapped(response, MAX_METADATA_BYTES)).trim();
  let json: unknown = null;
  try {
    if (body && isJsonDepthWithinLimit(body, 32)) json = JSON.parse(body);
  } catch {
    // Not JSON: the status still says what happened.
  }
  const isObject = json !== null && typeof json === 'object' && !Array.isArray(json);
  return { status: response.status, json: isObject ? (json as Record<string, unknown>) : null };
}

export interface DiscoveredRemoteOAuthMetadata {
  supported: boolean;
  requiresAuthOriginConfirmation?: boolean;
  error?: 'cross_origin_auth_confirmation_required' | 'community_mcp_vault_blocked';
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

interface ProbePlan {
  ok: boolean;
  reason?: string;
  normalizedRemote?: string;
  connectorOrigin?: string;
  confirmedOrigin?: string;
  prCandidates?: string[];
  fallbackCandidates?: string[];
}

const planProbe = (remoteUrl: string, confirmedAuthOrigin = '', selfHost = ''): ProbePlan =>
  callCoreWasm<{ plan: ProbePlan }>('mcp_vault_oauth_prepare_probe', { remoteUrl, confirmedAuthOrigin, selfHost }).plan;

/** Where a server signs its users in, from the metadata it publishes (RFC 9728, then RFC 8414). */
export async function probeRemoteMcpOAuthMetadata(params: ProbeParams): Promise<DiscoveredRemoteOAuthMetadata> {
  const settle = async (): Promise<DiscoveredRemoteOAuthMetadata> => {
    try {
      return await findSignInHost(params);
    } catch (err) {
      if (err instanceof Refused) return { supported: false, error: COMMUNITY_SERVER_REFUSAL.error };
      throw err;
    }
  };
  const active = getActiveRequestTracer(params.tracer);
  if (!active) return settle();
  const attributes = { 'url.full': sanitizeUrlForSpan(params.remoteUrl) };
  return active.withSpan('edgefetch.mcp.oauth_probe', { kind: 3, attributes }, async (span) => {
    const result = await settle();
    span.setAttribute('mcp.oauth.supported', Boolean(result.supported));
    if (result.error) span.setAttribute('edgefetch.outcome', result.error);
    return result;
  });
}

/** What the server says about itself: its own identifier, and the host that signs its users in. */
interface SignInSource {
  resourceUri: string;
  authIssuerUrl: string;
  allowedAuthOrigin: string;
  asCandidates: string[];
  scopes: string[];
}

async function findSignInHost(params: ProbeParams): Promise<DiscoveredRemoteOAuthMetadata> {
  const { selfHost } = params;
  const fetchFn = params.fetchFn ?? fetch;
  const plan = planProbe(params.remoteUrl, params.confirmedAuthOrigin, selfHost);
  const { normalizedRemote: remoteUrl, connectorOrigin } = plan;
  if (!plan.ok || !remoteUrl || !connectorOrigin) return { supported: false };
  checkAddresses(params.confirmedAuthOrigin, plan.confirmedOrigin);

  // A 404 or a network error means "not published there", so the next address is tried.
  const getMetadata = (url: string) =>
    requestJson(url, fetchFn, selfHost, { method: 'GET', headers: { accept: 'application/json' } }).catch(() => null);

  let source: SignInSource = {
    resourceUri: remoteUrl,
    authIssuerUrl: connectorOrigin,
    allowedAuthOrigin: connectorOrigin,
    asCandidates: plan.fallbackCandidates ?? [],
    scopes: [],
  };
  const hint = await challengeHint(remoteUrl, fetchFn, selfHost);
  for (const url of new Set([...(hint ? [hint] : []), ...(plan.prCandidates ?? [])])) {
    checkAddresses(url);
    const found = await getMetadata(url);
    if (found?.status !== 200) continue;
    if (!found.json) return { supported: false };
    const read = readResourceMetadata(found.json, remoteUrl, params, source);
    if ('supported' in read) return read;
    source = read;
    break;
  }

  for (const url of source.asCandidates) {
    checkAddresses(url);
    const found = await getMetadata(url);
    if (found?.status !== 200 || !found.json) continue;
    const { meta, abort } = callCoreWasm<{ meta: DiscoveredRemoteOAuthMetadata; abort: boolean }>('mcp_vault_oauth_validate_asm', {
      asm: found.json,
      expectedIssuerUrl: source.authIssuerUrl,
      allowedAuthOrigin: source.allowedAuthOrigin,
      connectorOrigin,
      resourceUri: source.resourceUri,
      prScopes: source.scopes,
      selfHost: selfHost ?? '',
    });
    checkAddresses(meta.authOrigin, meta.issuer, meta.authorizationEndpoint, meta.tokenEndpoint, meta.registrationEndpoint);
    if (meta.supported) return meta;
    if (abort) break;
  }
  return { supported: false };
}

/** The metadata address in the server's own 401 answer (RFC 9728 section 5.1). Null when it gives none. */
async function challengeHint(remoteUrl: string, fetchFn: typeof fetch, selfHost: string | undefined): Promise<string | null> {
  const target = isSafePublicHttpsUrl(remoteUrl, selfHost);
  if (!target.ok) return null;
  const ask = async (init: RequestInit): Promise<Response> => {
    const signal = AbortSignal.timeout(REQUEST_TIMEOUT_MS);
    const response = await fetchFn(target.normalized, { ...init, redirect: 'manual', signal });
    await response.body?.cancel().catch(() => undefined);
    return response;
  };
  const accept = 'application/json, text/event-stream';
  let response: Response;
  try {
    response = await ask({ method: 'GET', headers: { accept } });
    if (response.status === 405) {
      const body = JSON.stringify({ jsonrpc: '2.0', ...INITIALIZE_RPC });
      response = await ask({ method: 'POST', headers: { 'content-type': 'application/json', accept }, body });
    }
  } catch {
    return null;
  }
  if (response.status !== 401) return null;
  const challenge = response.headers.get('www-authenticate') ?? '';
  const named = /\bresource_metadata\s*=\s*(?:"([^"]+)"|([^\s,;]+))/i.exec(challenge);
  const url = isSafePublicHttpsUrl((named?.[1] ?? named?.[2] ?? '').trim(), selfHost);
  return url.ok ? url.normalized : null;
}

/** Reads RFC 9728 metadata. Gives the probe's final answer instead when the metadata cannot be used. */
function readResourceMetadata(
  prm: Record<string, unknown>,
  remoteUrl: string,
  params: ProbeParams,
  fallback: SignInSource,
): SignInSource | DiscoveredRemoteOAuthMetadata {
  const { result } = callCoreWasm<{
    result: Partial<Omit<SignInSource, 'scopes'>> &
      Pick<DiscoveredRemoteOAuthMetadata, 'requiresAuthOriginConfirmation' | 'error' | 'authOrigin' | 'connectorOrigin' | 'scopesSupported'> & {
        valid: boolean;
      };
  }>('mcp_vault_oauth_validate_prm', {
    prm,
    remoteUrl,
    confirmedAuthOrigin: params.confirmedAuthOrigin ?? '',
    selfHost: params.selfHost ?? '',
  });
  checkAddresses(result.authOrigin, result.authIssuerUrl, result.allowedAuthOrigin, ...(result.asCandidates ?? []));
  if (result.valid) {
    return {
      resourceUri: result.resourceUri ?? fallback.resourceUri,
      authIssuerUrl: result.authIssuerUrl ?? fallback.authIssuerUrl,
      allowedAuthOrigin: result.allowedAuthOrigin ?? fallback.allowedAuthOrigin,
      asCandidates: result.asCandidates ?? fallback.asCandidates,
      scopes: result.scopesSupported ?? [],
    };
  }
  if (!result.requiresAuthOriginConfirmation || !result.error) return { supported: false };
  return {
    supported: false,
    requiresAuthOriginConfirmation: true,
    error: result.error,
    ...(result.authOrigin ? { authOrigin: result.authOrigin } : {}),
    ...(result.connectorOrigin ? { connectorOrigin: result.connectorOrigin } : {}),
  };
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

async function startSignIn(params: StartParams): Promise<StartedSignIn> {
  const { selfHost } = params;
  const fetchFn = params.fetchFn ?? fetch;
  checkServer(params);
  const key = checkVaultKey(params.vaultMasterKey);
  const remote = isSafePublicHttpsUrl(params.remoteUrl, selfHost);
  if (!remote.ok) throw new Refused(400, 'invalid_remote_url', remote.reason);
  checkServer({ ...params, remoteUrl: remote.normalized, remoteOrigin: remote.origin });

  const plan = planProbe(remote.normalized, params.confirmedAuthOrigin, selfHost);
  if (!plan.ok) throw new Refused(400, 'invalid_confirmed_auth_origin', plan.reason ?? 'Invalid confirmedAuthOrigin');
  checkAddresses(params.confirmedAuthOrigin, plan.confirmedOrigin);

  const name = stripMcpSmugglingChars(params.name ?? '').trim().slice(0, 120) || remote.url.hostname;
  const slug = chooseSlug(params.slug, name);
  const autoRouteScrape = params.autoRouteScrape === true;
  const domains = validateConnectorDomains(params.domains, remote.origin, autoRouteScrape);
  if (!domains.ok) throw new Refused(400, 'invalid_domains', domains.error);

  const probe = { remoteUrl: remote.normalized, confirmedAuthOrigin: plan.confirmedOrigin, fetchFn, selfHost };
  const host = await requireSignInHost(probe, remote.origin);
  const hubOrigin = params.hubOrigin.replace(/\/+$/, '');
  const redirectUri = `${hubOrigin}/admin/mcp/oauth/callback`;
  const client = await chooseClient(params, host.registrationEndpoint, hubOrigin, redirectUri, fetchFn);
  const confirmedAuthOrigin = plan.confirmedOrigin === remote.origin ? '' : (plan.confirmedOrigin ?? '');

  const codeVerifier = bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)));
  const state = bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)));
  const { authorizationUrl, ...secret } = callCoreWasm<{ authorizationUrl: string; hkdfInfo: string; aad: string; plaintext: string }>(
    'mcp_vault_prepare_oauth_pkce_init',
    {
      userId: params.userId,
      remoteOrigin: remote.origin,
      authorizationEndpoint: host.authorizationEndpoint,
      tokenEndpoint: host.tokenEndpoint,
      clientId: client.id,
      clientSecret: client.secret,
      redirectUri,
      scope: params.scope ?? '',
      scopesSupported: host.scopesSupported ?? [],
      resource: host.resource ?? remote.normalized,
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
    userId: params.userId,
    slug,
    name,
    remoteUrl: remote.normalized,
    remoteOrigin: remote.origin,
    transport: params.transport === 'sse' ? 'sse' : 'streamable-http',
    domains: domains.domains,
    autoRouteScrape,
    ...(confirmedAuthOrigin ? { confirmedAuthOrigin } : {}),
    encryptedPkceBlob: `pkce2.${sealed.saltB64}.${sealed.ivB64}.${sealed.ctB64}`,
    expiresAt: (params.now ?? Date.now()) + MCP_OAUTH_STATE_TTL_MS,
  });
  return { authorizationUrl, bindCookieValue: await signBinding(key, params.userId, state, params.sessionCsrf), slug };
}

function chooseSlug(given: string | undefined, name: string): string {
  if (!given?.trim()) return normalizeMcpConnectorSlug(name);
  const slug = given.trim().toLowerCase();
  if (isValidMcpConnectorSlug(slug)) return slug;
  throw new Refused(
    400,
    'invalid_slug',
    'Connector slug must be 1..48 lowercase [a-z0-9_-] characters and must not contain "__".',
  );
}

async function requireSignInHost(probe: ProbeParams, remoteOrigin: string): Promise<DiscoveredRemoteOAuthMetadata> {
  const host = await probeRemoteMcpOAuthMetadata(probe);
  if (host.error === COMMUNITY_SERVER_REFUSAL.error) throw communityServer();
  if (host.error && host.authOrigin) {
    throw new Refused(
      409,
      host.error,
      `Remote MCP server (${remoteOrigin}) delegated OAuth to cross-origin authorization server ${host.authOrigin}. Pass confirmedAuthOrigin="${host.authOrigin}" after verifying this host.`,
      { authOrigin: host.authOrigin, connectorOrigin: host.connectorOrigin ?? remoteOrigin },
    );
  }
  if (!host.supported || !host.authorizationEndpoint || !host.tokenEndpoint) {
    throw new Refused(
      400,
      'oauth_metadata_not_found',
      'Remote MCP server did not advertise valid HTTPS OAuth 2.1 authorization_endpoint and token_endpoint.',
    );
  }
  return host;
}

const trimmed = (value: unknown): string => (typeof value === 'string' ? value.trim() : '');

/** The client to sign in as: the member's own, else one the host registers for us, else the hub's public document. */
async function chooseClient(
  params: StartParams,
  registrationEndpoint: string | undefined,
  hubOrigin: string,
  redirectUri: string,
  fetchFn: typeof fetch,
): Promise<{ id: string; secret: string }> {
  const given = { id: trimmed(params.clientId), secret: trimmed(params.clientSecret) };
  if (given.id) return given;
  if (registrationEndpoint) {
    const registered = await requestJson(registrationEndpoint, fetchFn, params.selfHost, {
      method: 'POST',
      headers: { 'content-type': 'application/json', accept: 'application/json' },
      body: JSON.stringify({
        client_name: 'EdgeFetch Federated MCP Hub',
        redirect_uris: [redirectUri],
        grant_types: ['authorization_code', 'refresh_token'],
        response_types: ['code'],
        token_endpoint_auth_method: 'none',
      }),
    }).catch(() => null);
    const id = registered?.status === 200 || registered?.status === 201 ? trimmed(registered.json?.client_id) : '';
    if (id) return { id, secret: trimmed(registered?.json?.client_secret) || given.secret };
  }
  return { id: `${hubOrigin}/.well-known/edgefetch-bot.json`, secret: given.secret };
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
  const { userId, state } = params;
  const key = checkVaultKey(params.vaultMasterKey);
  if (!params.code || !state) {
    throw new Refused(400, 'missing_code_or_state', 'Missing OAuth authorization code or state.');
  }
  if (!(await bindingMatches(params.bindCookieHeader, key, userId, state, params.sessionCsrf))) {
    throw new Refused(403, 'invalid_oauth_state_binding', 'OAuth state cookie binding mismatch.');
  }
  const now = params.now ?? Date.now();
  const pending = await params.vaultStore.consumeOAuthState(await sha256Base64Url(state), userId, now);
  if (!pending) {
    throw new Refused(400, 'expired_or_unknown_state', 'OAuth state expired, replayed, or belongs to another user.');
  }
  checkServer(pending);

  const started = await openStartedSignIn(pending, userId, key);
  const issuer = withoutTrailingSlash(started.issuer);
  const answeredBy = (params.iss ?? '').trim();
  if (answeredBy && (!issuer || withoutTrailingSlash(answeredBy) !== issuer)) {
    throw new Refused(400, 'oauth_issuer_mismatch', 'Authorization callback iss parameter did not match expected issuer.');
  }
  const confirmedAuthOrigin = started.confirmedAuthOrigin.trim().toLowerCase();
  if (confirmedAuthOrigin !== (pending.confirmedAuthOrigin ?? '').trim().toLowerCase()) {
    throw new Refused(400, 'corrupt_pkce_state', 'Confirmed authorization origin mismatch in pending OAuth state.');
  }
  const tokenEndpoint = checkTokenEndpoint(started, issuer, confirmedAuthOrigin, pending.remoteOrigin, params.selfHost);
  const tokens = await exchangeCode(params, started, tokenEndpoint, now);

  const server = await storeConnector(params, pending, now, {
    kind: 'oauth2',
    pinnedOrigin: pending.remoteOrigin,
    pinnedUrl: pending.remoteUrl,
    oauth: {
      ...tokens,
      tokenType: 'Bearer',
      ...(issuer ? { issuer } : {}),
      resource: started.resource || pending.remoteUrl,
      tokenEndpoint,
      ...(confirmedAuthOrigin ? { confirmedAuthOrigin } : {}),
      clientId: started.clientId,
      ...(started.clientSecret ? { clientSecret: started.clientSecret } : {}),
    },
  });
  return { server };
}

const withoutTrailingSlash = (url: string): string => url.trim().replace(/\/+$/, '');

const STARTED_FIELDS = [
  'codeVerifier',
  'tokenEndpoint',
  'authorizationEndpoint',
  'clientId',
  'clientSecret',
  'issuer',
  'confirmedAuthOrigin',
  'redirectUri',
  'resource',
] as const;

/** What the first half sealed for the second. A field that was not set is empty. */
type StartedSecrets = Record<(typeof STARTED_FIELDS)[number], string>;

async function openStartedSignIn(pending: PendingMcpOAuthStateRow, userId: string, cleanKey: string): Promise<StartedSecrets> {
  const envelope = callCoreWasm<{ ok: boolean; hkdfInfo: string; aad: string; saltB64: string; ivB64: string; ctB64: string }>(
    'mcp_vault_prepare_pkce_unseal',
    { userId, remoteOrigin: pending.remoteOrigin, ciphertext: pending.encryptedPkceBlob },
  );
  const plaintext = envelope.ok ? await openWithVaultKeyAead({ ...envelope, cleanKey }) : null;
  const opened =
    plaintext === null
      ? null
      : callCoreWasm<{ ok: boolean; blob?: Record<string, unknown> }>('mcp_vault_verify_pkce_unseal', { plaintext });
  const blob = opened?.ok ? (opened.blob ?? {}) : {};
  const started = Object.fromEntries(
    STARTED_FIELDS.map((name) => [name, typeof blob[name] === 'string' ? blob[name] : '']),
  ) as StartedSecrets;
  if (!started.codeVerifier || !started.tokenEndpoint || !started.clientId) {
    throw new Refused(400, 'corrupt_pkce_state', 'Unable to unseal PKCE verifier.');
  }
  return started;
}

function checkTokenEndpoint(
  started: StartedSecrets,
  expectedIssuer: string,
  confirmedAuthOrigin: string,
  remoteOrigin: string,
  selfHost = '',
): string {
  const { tokenEndpoint } = started;
  const check = callCoreWasm<{ ok: boolean; normalizedUrl?: string; status?: number; error?: string; message?: string }>(
    'mcp_vault_oauth_validate_token_ep',
    { tokenEndpoint, expectedIssuer, confirmedAuthOrigin, remoteOrigin, selfHost },
  );
  if (!check.ok || !check.normalizedUrl) {
    throw new Refused(check.status ?? 400, check.error ?? 'unsafe_token_endpoint', check.message ?? 'Invalid token endpoint');
  }
  checkAddresses(confirmedAuthOrigin, expectedIssuer, started.authorizationEndpoint, tokenEndpoint, check.normalizedUrl);
  return check.normalizedUrl;
}

interface IssuedTokens {
  accessToken: string;
  refreshToken?: string;
  expiresAt?: number;
  scope?: string;
}

async function exchangeCode(
  params: CallbackParams,
  started: StartedSecrets,
  tokenEndpoint: string,
  now: number,
): Promise<IssuedTokens> {
  const form = new URLSearchParams({
    grant_type: 'authorization_code',
    code: params.code,
    redirect_uri: started.redirectUri,
    client_id: started.clientId,
    code_verifier: started.codeVerifier,
  });
  if (started.clientSecret) form.set('client_secret', started.clientSecret);
  if (started.resource) form.set('resource', started.resource);
  const { status, json } = await requestJson(tokenEndpoint, params.fetchFn ?? fetch, params.selfHost, {
    method: 'POST',
    headers: { 'content-type': 'application/x-www-form-urlencoded', accept: 'application/json' },
    body: form.toString(),
  }).catch((err: unknown) => {
    throw new Refused(502, 'token_exchange_failed', err instanceof Error ? err.message : 'Downstream OAuth token exchange failed');
  });

  const accessToken = headerSafe(json?.access_token);
  if (status !== 200 || !accessToken) {
    const reason = [json?.error_description, json?.error].find((v) => typeof v === 'string') ?? `HTTP ${status}`;
    const shown = stripMcpSmugglingChars(String(reason)).slice(0, 160);
    throw new Refused(502, 'token_exchange_rejected', `Downstream OAuth server rejected code exchange: ${shown}`);
  }
  const refreshToken = headerSafe(json?.refresh_token);
  const lifetimeSec = Number(json?.expires_in);
  return {
    accessToken,
    ...(refreshToken ? { refreshToken } : {}),
    ...(Number.isFinite(lifetimeSec) && lifetimeSec > 0 ? { expiresAt: now + Math.floor(lifetimeSec * 1_000) } : {}),
    ...(typeof json?.scope === 'string' && json.scope ? { scope: json.scope.slice(0, 400) } : {}),
  };
}

/** A token, or '' when it holds a character that would end the request header it goes into. */
function headerSafe(value: unknown): string {
  const token = trimmed(value);
  return /[\r\n\0]/.test(token) ? '' : token;
}

async function storeConnector(
  params: CallbackParams,
  pending: PendingMcpOAuthStateRow,
  now: number,
  payload: VaultSecretPayload,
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
    payload,
  });
  if (!sealed.ok) throw new Refused(sealed.status, sealed.error, sealed.message);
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
    authSummary: buildMaskedAuthSummary(payload),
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
