/** Calls of the OAuth and browser rules, which are in Go (`internal/hubrules`). */
import type { HubEventInput } from '../activity-log';
import type { OAuthRefusal } from '../github-auth';
import { callCoreWasm } from '../wasm-bridge';
import type { OAuthAdmissionQuotaTier } from './types';

const redirectAllowlistCache = new Map<string, string[]>();

/** Parses `OAUTH_REDIRECT_ALLOWLIST` without PSL/shared-hosting restrictions, memoized per raw value so warm public routes stay zero-WASM. */
export function parseRedirectAllowlist(raw?: string): string[] {
  const trimmed = (raw ?? '').trim();
  if (!trimmed) return [];
  const hit = redirectAllowlistCache.get(trimmed);
  if (hit) return hit;
  const hosts = callCoreWasm<{ hosts: string[] }>('parse_redirect_allowlist', { raw: trimmed }).hosts ?? [];
  if (redirectAllowlistCache.size < 64) redirectAllowlistCache.set(trimmed, hosts);
  return hosts;
}

/** Where the hub is reached, and the hosts that may be sent codes besides the caller's own computer. */
export interface OAuthSite {
  origin: string;
  allowed: readonly string[];
}

interface ConcurrencyLimitSpec {
  max: number;
  message: string;
}

export interface CallerLimitsConfig {
  scrape: ConcurrencyLimitSpec;
  interact: ConcurrencyLimitSpec;
  map: ConcurrencyLimitSpec;
  extract: ConcurrencyLimitSpec;
  extractUrl: ConcurrencyLimitSpec;
  extractRefusal: string;
  maxExtractUrls: number;
  maxMemberJobsPerMinute: number;
  memberJobWindowMs: number;
  maxIngestTabsPerMinute: number;
  ingestTabWindowMs: number;
  maxMemberSearchChunks: number;
  maxMemberSearchBytes: number;
  defaultRetryAfterSec: string;
  badJsonMessage: string;
  malformedPathMessage: string;
}

interface McpMethodPolicy {
  post?: boolean;
  status?: number;
  allow?: string;
  error?: string;
}

export interface McpHttpPolicy {
  maxBodyBytes: number;
  corsAllowMethods: string;
  corsAllowHeaders: string;
  corsExposeHeaders: string;
  corsVary: string;
  forbiddenOriginError: string;
  defaultUserAgent: string;
  authRefusals: Record<'insufficient_scope' | 'unauthorized', { error: string; message: string }>;
  methods: Record<string, McpMethodPolicy>;
  defaultMethod: McpMethodPolicy;
}

interface AdminPolicyConfig {
  mutatingMethods: string[];
  ownerOnlyRefusal: { status: number; error: string; message?: string };
  csrfRefusal: { status: number; error: string; message?: string };
  originRefusal: { status: number; error: string; message?: string };
  loginMaxBodyBytes: number;
  logoutMaxBodyBytes: number;
  gapRadarDays: number;
  gapRadarLimit: number;
}

interface CallerKeysPolicyConfig {
  lastUsedWriteMs: number;
  eventsMaxRead: number;
  eventsDefaultLimit: number;
  legacyKinds: Array<'caller_token' | 'caller_token_previous' | 'mcp_token'>;
}

interface OAuthLimits {
  supportedScopes: string[];
  defaultScopes: string[];
  codeTtlMs: number;
  accessTokenTtlMs: number;
  accessOverlapGraceMs: number;
  confidentialRefreshGraceMs: number;
  refreshTokenTtlMs: number;
  /** Of a browser signed in to `/admin`. */
  sessionTtlMs: number;
  attemptWindowMs: number;
  maxFailedLogins: number;
  maxFailedCallbacks: number;
  maxRegistrations: number;
  pendingClientProtectMs: number;
  globalRegistrationWindowMs: number;
  maxGlobalRegistrationsPerMinute: number;
  maxRegistrationBodyBytes: number;
  gitHubStateTtlMs: number;
  gitHubStateReplayTtlMs: number;
  rotationWindowMs: number;
  routeScopes: Record<'fetch' | 'read' | 'connector', string[]>;
  callerLimits: CallerLimitsConfig;
  defaultDevTelemetry: {
    enabled: boolean;
    source: 'default_off' | 'env' | 'admin_opt_in' | 'admin_opt_out' | 'do_not_track';
    doNotTrack: boolean;
    endpoint: string;
  };
  mcpHttp: McpHttpPolicy;
  admissionMethods: string[];
  adminPolicy: AdminPolicyConfig;
  callerKeys: CallerKeysPolicyConfig;
}

/** A registered client, or what a client says about itself. */
export interface OAuthClient {
  clientId: string;
  clientName: string;
  redirectUris: string[];
  applicationType?: string;
  tokenEndpointAuthMethod?: 'none' | 'client_secret_post' | 'client_secret_basic';
  clientSecretHash?: string;
}

/** What a person is asked to allow. */
export interface Consent {
  clientId: string;
  clientName: string;
  redirectUri: string;
  state: string;
  codeChallenge: string;
  scopes: string[];
  resource: string;
  csrf: string;
  exp: number;
}

/** Ends a request in the browser: with a page that shows the message, or by sending the browser to the location. */
export interface PageRefusal {
  status: number;
  outcome: string;
  message?: string;
  location?: string;
}

/** How much of the OAuth storage one user, and all users together, may fill. */
export interface UserQuota {
  tier: OAuthAdmissionQuotaTier;
  grants: number;
  tokens: number;
  codes: number;
  globalTokens: number;
  globalCodes: number;
}

const answers = new Map<string, unknown>();

/**
 * Asks the engine, and keeps the answer for the next request with the same question. Only for questions about the
 * settings, the address or the route: what a caller presents is secret and does not belong in here.
 */
export function askOnce<T>(op: string, question: unknown): T {
  const key = `${op} ${JSON.stringify(question)}`;
  if (!answers.has(key)) {
    const answer = callCoreWasm<T>(op, question);
    // Origins and paths come from callers, who could fill the memory with them.
    if (answers.size >= 200) answers.clear();
    answers.set(key, answer);
  }
  return answers.get(key) as T;
}

/** Test hook: forgets memoized answers for one engine op without disturbing unrelated memos. */
export function forgetAskOnceOpForTests(op: string): void {
  const prefix = `${op} `;
  for (const key of answers.keys()) {
    if (key.startsWith(prefix)) answers.delete(key);
  }
}

/** Where events go: the activity log of the hub. */
export type EventSink = (ev: HubEventInput) => Promise<void> | void;

/** Writes a known event to the activity log. Go words it, and cleans the details. */
export async function writeAudit(sink: EventSink | undefined, name: string, details: Record<string, unknown>): Promise<void> {
  await sink?.(callCoreWasm<HubEventInput>('audit_event', { name, details }));
}

/** The reply of the OAuth endpoints for an outcome that needs no look at the request. */
export function oauthRefusal(outcome: string): OAuthRefusal {
  return askOnce<{ refusal: OAuthRefusal }>('refusal', { outcome }).refusal;
}

export function quotaRefusal(description: string): OAuthRefusal {
  return askOnce<{ refusal: OAuthRefusal }>('refusal', { where: 'quota', description }).refusal;
}

/** Why the sign-in page or the consent page did not let someone through. */
export function pageRefusal(where: 'login' | 'consent', outcome: string, retryAfterSec = 0): Required<Omit<PageRefusal, 'location'>> {
  return callCoreWasm<{ refusal: Required<Omit<PageRefusal, 'location'>> }>('refusal', { where, outcome, retryAfterSec }).refusal;
}

export function oauthLimits(): OAuthLimits {
  return askOnce<OAuthLimits>('oauth_limits', {});
}

export function callerKeyOAuthScopes(scopes: readonly string[]): string[] {
  return askOnce<{ scopes: string[] }>('caller_key_oauth_scopes', { scopes: [...scopes] }).scopes ?? [];
}

/** The name of a cookie of the hub: with the `__Host-` prefix if browsers reach it over HTTPS. */
export function cookieName(
  name: string,
  url: URL,
  publicOrigin?: string,
): { name: string; secure: boolean; mcpBindName: string; callbackUrl: string } {
  return askOnce('cookie_name', { name, self: url.origin, public: publicOrigin });
}

/** Reads a cookie that the hub set under `cookieName`. */
export function readHostCookie(header: string | null, name: string, secure: boolean): string {
  return header ? callCoreWasm<{ value: string }>('read_cookie', { header, name, secure, host: true }).value : '';
}

export function readCookie(header: string | null, name: string): string | null {
  if (!header) return null;
  const { value, found } = callCoreWasm<{ value: string; found: boolean }>('read_cookie', { header, name });
  return found ? value : null;
}

/** Whether an access token was issued for the hub at this origin. */
export function isTokenFor(resource: string, origin: string): boolean {
  return askOnce<{ same: boolean }>('oauth_token_is_for', { resource, origin }).same;
}

export function readOAuthForm(
  contentType: string,
  body: string,
  authorization?: string,
): { params?: Record<string, string>; problem?: string; hasBasicAuth?: boolean } {
  return callCoreWasm('oauth_form', { contentType, body, ...(authorization ? { authorization } : {}) });
}

export interface RegistrationRejectionDiag {
  reason: string;
  problem?: string;
  redirectUris: string[];
  grantTypes: string[];
  responseTypes: string[];
  tokenEndpointAuthMethod?: string;
  userAgent?: string;
}

export function readRegistration(
  site: OAuthSite,
  body: string,
  opts?: {
    logRejected?: boolean;
    userAgent?: string;
    clientId?: string;
    clientSecret?: string;
    clientSecretHash?: string;
    now?: number;
  },
): { client: OAuthClient; refusal?: OAuthRefusal; reply?: object; diagnostic?: RegistrationRejectionDiag } {
  return callCoreWasm('oauth_register', {
    ...site,
    body,
    ...(opts?.logRejected ? { logRejected: true, userAgent: opts.userAgent ?? '' } : {}),
    ...(opts?.clientId ? { clientId: opts.clientId, now: opts.now ?? 0 } : {}),
    ...(opts?.clientSecret && opts?.clientSecretHash
      ? { clientSecret: opts.clientSecret, clientSecretHash: opts.clientSecretHash }
      : {}),
  });
}

export function verifyClientAuth(
  client: OAuthClient | null,
  clientId: string,
  presentedSecretHash: string,
): OAuthRefusal | undefined {
  return callCoreWasm<{ refusal?: OAuthRefusal }>('oauth_verify_client', {
    client,
    clientId,
    presentedSecretHash,
  }).refusal;
}

export function rejectedTokenDiag(input: {
  grantType?: string;
  clientId?: string;
  authMethod?: string;
  userAgent?: string;
  refusal: OAuthRefusal;
}): Record<string, string> {
  return callCoreWasm('oauth_token_rejected_diag', {
    grantType: input.grantType ?? '',
    clientId: input.clientId ?? '',
    authMethod: input.authMethod ?? '',
    userAgent: input.userAgent ?? '',
    refusal: input.refusal,
  });
}

export function rejectedRegistrationDiag(input: {
  body?: string;
  userAgent?: string;
  refusal: OAuthRefusal;
}): RegistrationRejectionDiag {
  return callCoreWasm('oauth_register_rejected_diag', {
    body: input.body ?? '',
    userAgent: input.userAgent ?? '',
    outcome: input.refusal.outcome,
    code: input.refusal.code,
    description: input.refusal.description ?? '',
  });
}

export function isClientDocument(site: OAuthSite, clientId: string): boolean {
  return callCoreWasm<{ allowed: boolean }>('oauth_client_document', { ...site, clientId }).allowed;
}

export function readClientDocument(site: OAuthSite, clientId: string, status: number, body: string): OAuthClient | null {
  return callCoreWasm<{ client: OAuthClient | null }>('oauth_client_document', { ...site, clientId, status, body }).client;
}

export function checkAuthorize(
  site: OAuthSite,
  input: {
    query: string;
    client: OAuthClient | null;
    signedIn: boolean;
    withGitHub: boolean;
    githubLogin?: string;
    role?: string;
    path?: string;
    githubAuthEnabled?: boolean;
    csrf?: string;
    now?: number;
  },
): {
  consent: Consent;
  refusal?: PageRefusal;
  ttlMs: number;
  maxAgeSec: number;
  external: boolean;
  sessionMayConsent: boolean;
  signedInLabel?: string;
  githubLoginUrl?: string;
} {
  return callCoreWasm('oauth_authorize', { ...site, ...input });
}

export function checkConsent(
  site: OAuthSite,
  input: {
    form: Record<string, string>;
    consent: Consent | null;
    cookieCsrf: string;
    now: number;
    code: string;
    signedIn: boolean;
    withGitHub: boolean;
    sessionUserId?: string;
    sessionRole?: string;
    ownerSecrets?: string[];
    hasOwnerTokenAuth?: boolean;
    githubAuthEnabled?: boolean;
  },
): {
  refusal?: PageRefusal;
  authorized?: boolean;
  bySession?: boolean;
  clearFailures?: boolean;
  recordFailure?: boolean;
  unauthorizedRefusal?: Required<Omit<PageRefusal, 'location'>>;
  userId?: string;
  userRole?: 'owner' | 'member';
  location?: string;
  expiresAt?: number;
  external?: boolean;
  sessionMayConsent?: boolean;
  githubLoginUrl?: string;
} {
  return callCoreWasm('oauth_consent', { ...site, ...input });
}

export function readCodeRequest(params: Record<string, string>): {
  request: { code: string; verifier: string; clientId: string };
  refusal?: OAuthRefusal;
} {
  return callCoreWasm('oauth_code_request', { params });
}

export function checkCode(
  params: Record<string, string>,
  issued: Partial<Consent> | null,
  challenge: string,
  origin: string,
): OAuthRefusal | undefined {
  return callCoreWasm<{ refusal?: OAuthRefusal }>('oauth_code', { params, issued, challenge, origin }).refusal;
}

export function formatRefreshMint(input: {
  grantId: string;
  generation: number;
  clientId: string;
  random: string;
}): { signed: string; prefix: string; sigLen: number } {
  return callCoreWasm('oauth_refresh_lineage', { mint: input });
}

export function planRefreshRotation(input: {
  presented: string;
  clientId: string;
  active?: { grantId: string; rotationCounter: number; clientId: string; userId: string; limited: boolean } | null;
  randomGrant: string;
  randomRefresh: string;
  now: number;
}): {
  clientId?: string;
  refusal?: OAuthRefusal;
  checkLiveUser?: boolean;
  nextGrantId?: string;
  nextGeneration?: number;
  mint?: { signed: string; prefix: string; sigLen: number };
  accessExpiresAt?: number;
  refreshExpiresAt?: number;
  expectedRotationCounter?: number;
  upgradeLegacyGrantId?: string;
  lineage?: { signed?: string; grantId?: string; generation: number; signature?: string };
} {
  return callCoreWasm('oauth_refresh_lineage', { plan: input });
}

/** The answer with a new pair of tokens. */
export function tokenReply(access: string, refresh: string, scopes: string[], resource: string): object {
  return callCoreWasm('oauth_token_reply', { access, refresh, scopes, resource });
}
