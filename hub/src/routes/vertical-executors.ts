/** `company` and `salaries`, shared by the MCP tools and the REST routes. */
import { findCompanyPlaces } from '../google-places';
import { executeFederatedMcpQuery, type QueryMcpCallInput } from '../mcp-federation';
import { mayCallServers } from '../oauth';
import { executeSalariesCall, type SalariesToolPayload } from '../salaries';
import type { RouteContext } from './context';

export function makeVerticalExecutors(c: RouteContext, sourceLabel: string, callerUserId: string) {
  const { env, askNode, url, vaultStore, federationPolicyOpts, safePublicFetch } = c;

  // A connected Google Maps server is called for the caller, so that needs the scope for it.
  const askConnected = mayCallServers()
    ? (input: QueryMcpCallInput) =>
        executeFederatedMcpQuery({
          userId: callerUserId,
          input,
          vaultStore,
          ...federationPolicyOpts(),
          vaultMasterKey: env.VAULT_MASTER_KEY,
          fetchFn: safePublicFetch,
          selfHost: url.hostname,
        })
    : undefined;
  const apiKey = typeof env.GOOGLE_MAPS_API_KEY === 'string' ? env.GOOGLE_MAPS_API_KEY.trim() : '';
  const hasMaps = Boolean(askConnected || apiKey);
  const secContact = typeof env.SEC_CONTACT === 'string' ? env.SEC_CONTACT.trim() : '';
  return {
    company: (args: Record<string, unknown>) =>
      askNode({
        path: '/v1/company',
        payload: args,
        userId: callerUserId,
        source: `${sourceLabel}-company`,
        company: async () => ({
          ...(hasMaps
            ? { places: args.includePlaces === false ? '' : await findCompanyPlaces(args, { askConnected, apiKey, fetchFn: safePublicFetch }) }
            : {}),
          ...(secContact ? { secContact } : {}),
        }),
      }),
    salaries: (args: Record<string, unknown>) =>
      executeSalariesCall({
        payload: args as SalariesToolPayload,
        env: { ...(env.META ? { META: env.META } : {}) },
        runJobsSearch: ({ query, locations, company }) =>
          askNode({
            path: '/v1/jobs',
            payload: { query, ...(locations ? { locations } : {}), ...(company ? { company } : {}), limit: 50, includeBuiltIn: false },
            userId: callerUserId,
            source: `${sourceLabel}-salaries`,
          }),
      }),
  };
}
