/** `company` and `salaries`, shared by the MCP tools and the REST routes. */
import { findCompanyPlaces } from '../google-places';
import { resolveOperatorUserAgent } from '../keyed-fetch';
import { executeFederatedMcpQuery, type QueryMcpCallInput } from '../mcp-federation';
import { getActiveCallerAuthContext, mayCallServers } from '../oauth';
import { executeSalariesCall, type SalariesToolPayload } from '../salaries';
import type { RouteContext } from './context';

const PLACEHOLDER_SEC_DOMAINS = new Set([
  'yourdomain.com',
  'your-domain.com',
  'yourcompany.com',
  'your-company.com',
  'placeholder.com',
  'changeme.com',
  'localhost',
  'invalid',
]);

const PLACEHOLDER_SEC_LOCALS = new Set([
  'your-email',
  'youremail',
  'your_email',
  'changeme',
  'change-me',
  'placeholder',
  'replace-me',
  'replaceme',
  'todo',
  'none',
  'null',
]);

const PLACEHOLDER_SEC_EXACT = new Set([
  'you@example.com',
  'user@example.com',
  'email@example.com',
  'name@example.com',
  'your@example.com',
  'bot@edgefetch.dev',
]);

/** Validates `SEC_CONTACT`, requiring a safe single-line non-placeholder email address. */
export function resolveValidSecContact(raw: unknown): string {
  if (typeof raw !== 'string') return '';
  if (/[\r\n]/.test(raw)) return '';
  const trimmed = raw.trim();
  if (!trimmed) return '';
  for (const field of trimmed.split(/\s+/)) {
    const cand = field.replace(/^[()<>[\]{},;"']+|[()<>[\]{},;"']+$/g, '').replace(/^mailto:/i, '');
    if (cand.length < 6 || cand.length > 96) continue;
    const at = cand.indexOf('@');
    if (at <= 0 || at !== cand.lastIndexOf('@')) continue;
    const local = cand.slice(0, at);
    const domain = cand.slice(at + 1);
    if (!/^[A-Za-z0-9._%+-]+$/.test(local)) continue;
    if (!/^[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+$/.test(domain)) continue;
    const tld = domain.slice(domain.lastIndexOf('.') + 1);
    if (tld.length < 2 || !/^[A-Za-z]+$/.test(tld)) continue;
    const localLower = local.toLowerCase();
    const domainLower = domain.toLowerCase();
    if (PLACEHOLDER_SEC_LOCALS.has(localLower)) continue;
    if (PLACEHOLDER_SEC_DOMAINS.has(domainLower) || domainLower.endsWith('.invalid') || domainLower.endsWith('.localhost')) continue;
    if (PLACEHOLDER_SEC_EXACT.has(`${localLower}@${domainLower}`)) continue;
    return cand;
  }
  return '';
}

export function makeVerticalExecutors(c: RouteContext, sourceLabel: string, callerUserId: string) {
  const { env, askNode, url, vaultStore, federationPolicyOpts, safePublicFetch } = c;

  // A connected Google Maps server is called for the caller, so that needs the scope for it.
  const callerScopes = getActiveCallerAuthContext()?.scopes;
  const askConnected = mayCallServers()
    ? (input: QueryMcpCallInput) =>
        executeFederatedMcpQuery({
          userId: callerUserId,
          ...(callerScopes !== undefined ? { scopes: callerScopes } : {}),
          input,
          vaultStore,
          ...federationPolicyOpts(),
          vaultMasterKey: env.VAULT_MASTER_KEY,
          fetchFn: safePublicFetch,
          selfHost: url.hostname,
          ...(resolveOperatorUserAgent(env) ? { userAgent: resolveOperatorUserAgent(env) } : {}),
        })
    : undefined;
  const apiKey = typeof env.GOOGLE_MAPS_API_KEY === 'string' ? env.GOOGLE_MAPS_API_KEY.trim() : '';
  const hasMaps = Boolean(askConnected || apiKey);
  const secContact = resolveValidSecContact(env.SEC_CONTACT);
  return {
    company: (args: Record<string, unknown>) =>
      askNode({
        path: '/v1/company',
        payload: args,
        userId: callerUserId,
        source: `${sourceLabel}-company`,
        company: async () => ({
          ...(hasMaps && args.includePlaces !== false ? { places: await findCompanyPlaces(args, { askConnected, apiKey, fetchFn: safePublicFetch }) } : {}),
          ...(secContact ? { secContact } : {}),
        }),
      }),
    salaries: (args: Record<string, unknown>) =>
      executeSalariesCall({
        payload: args as SalariesToolPayload,
        env: { ...(env.META ? { META: env.META } : {}) },
        runJobsSearch: (payload) =>
          askNode({
            path: '/v1/jobs',
            payload,
            userId: callerUserId,
            source: `${sourceLabel}-salaries`,
          }),
      }),
  };
}
