/** Calls of the OAuth and browser rules, which are in Go (`internal/hubrules`). */
import type { OAuthRefusal } from '../github-auth';
import { callCoreWasm } from '../wasm-bridge';
import type { OAuthAdmissionQuotaTier } from './types';

/** Where the hub is reached, and the hosts that may be sent codes besides the caller's own computer. */
export interface OAuthSite {
  origin: string;
  allowed: readonly string[];
}

interface OAuthLimits {
  supportedScopes: string[];
  defaultScopes: string[];
  codeTtlMs: number;
  accessTokenTtlMs: number;
  refreshTokenTtlMs: number;
  /** Of a browser signed in to `/admin`. */
  sessionTtlMs: number;
  attemptWindowMs: number;
  maxFailedLogins: number;
  maxFailedCallbacks: number;
  maxRegistrations: number;
  rotationWindowMs: number;
}

/** A registered client, or what a client says about itself. */
export interface OAuthClient {
  clientId: string;
  clientName: string;
  redirectUris: string[];
  applicationType?: string;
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

export function oauthLimits(): OAuthLimits {
  return askOnce<OAuthLimits>('oauth_limits', {});
}

/** The name of a cookie of the hub: with the `__Host-` prefix if browsers reach it over HTTPS. */
export function cookieName(name: string, url: URL, publicOrigin?: string): { name: string; secure: boolean } {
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

export function readOAuthForm(contentType: string, body: string): { params?: Record<string, string>; problem?: string } {
  return callCoreWasm('oauth_form', { contentType, body });
}

export function readRegistration(site: OAuthSite, body: string): { client: OAuthClient; refusal?: OAuthRefusal } {
  return callCoreWasm('oauth_register', { ...site, body });
}

export function isClientDocument(site: OAuthSite, clientId: string): boolean {
  return callCoreWasm<{ allowed: boolean }>('oauth_client_document', { ...site, clientId }).allowed;
}

export function readClientDocument(site: OAuthSite, clientId: string, status: number, body: string): OAuthClient | null {
  return callCoreWasm<{ client: OAuthClient | null }>('oauth_client_document', { ...site, clientId, status, body }).client;
}

export function checkAuthorize(
  site: OAuthSite,
  input: { query: string; client: OAuthClient | null; signedIn: boolean; withGitHub: boolean },
): { consent: Consent; refusal?: PageRefusal; ttlMs: number; external: boolean; sessionMayConsent: boolean } {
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
  },
):
  | { refusal: PageRefusal }
  | { refusal?: undefined; location: string; expiresAt: number; external: boolean; sessionMayConsent: boolean } {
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

/** What a refresh token says about itself. Nothing of it counts before the signature is checked over `signed`. */
export function readLineage(
  token: string,
  clientId: string,
): { signed?: string; grantId?: string; generation: number; signature?: string } {
  return callCoreWasm('oauth_refresh_lineage', { token, clientId });
}

export interface RotationDecision {
  action: 'rotate' | 'refuse' | 'revoke' | 'expire' | 'slow_down';
  retryAfterSec?: number;
}

/** `token` is null unless the hub issued the presented refresh token. */
export function checkRotation(input: {
  clientId: string;
  now: number;
  token: { clientId: string; expiresAt: number; used: boolean } | null;
  windowCount: number;
  windowEnd: number;
}): RotationDecision {
  return callCoreWasm('oauth_rotation', input);
}
