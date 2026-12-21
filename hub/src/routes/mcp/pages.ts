/** MCP tools that fetch and read pages. */
import { EXTRACT_REFUSAL, inPlaces, INTERACT_LIMIT, MAP_LIMIT, SCRAPE_LIMIT, takeExtractPlaces, takePlaces } from '../../caller-limits';
import type { McpServerDeps } from '../../mcp-call';
import { tryScrapeViaConnectedMcp } from '../../mcp-federation';
import { resolveCallerUserId } from '../../mcp-vault';
import type { NodeCall } from '../../node-processing';
import { getActiveCallerAuthContext } from '../../oauth';
import type { RouteContext } from '../context';

const callerOf = (principal?: string, userId?: string): string =>
  userId ?? getActiveCallerAuthContext()?.userId ?? resolveCallerUserId({ principal });

export function fetchTool(c: RouteContext): NonNullable<McpServerDeps['executeFetch']> {
  return async ({ target, site, body, principal, hydrateInline }) => {
    const release = takePlaces(SCRAPE_LIMIT, callerOf(principal));
    const fetched = () =>
      c.executeHubFetch(target, body, site, `mcp:${principal ?? 'client'}`, undefined, hydrateInline ?? true, undefined, undefined, true);
    const out = await inPlaces(release, SCRAPE_LIMIT.message, fetched);
    return 'bodyText' in out ? out : { status: out.status, via: 'hub', bodyText: JSON.stringify(out.body), retryAfter: '2' };
  };
}

export function scrapeTool(c: RouteContext): NonNullable<McpServerDeps['executeScrape']> {
  const { vaultStore, federationPolicyOpts, env, safePublicFetch, url } = c;

  return async ({ args, principal, userId }) => {
    const effectiveUserId = callerOf(principal, userId);
    const { interact: _smuggledInteract, sessionId: _smuggledSessionId, ...cleanArgs } = args as Record<string, unknown>;
    return inPlaces(takePlaces(SCRAPE_LIMIT, effectiveUserId), SCRAPE_LIMIT.message, async () => {
      if (cleanArgs.auth || cleanArgs.preferMcp === true || effectiveUserId !== 'owner') {
        cleanArgs.visibility = 'private';
      }
      if (typeof cleanArgs.url === 'string' && cleanArgs.url.trim() && cleanArgs.useConnectedMcp !== false) {
        const mcpOut = await tryScrapeViaConnectedMcp({
          userId: effectiveUserId,
          targetUrl: cleanArgs.url.trim(),
          ...(typeof cleanArgs.query === 'string' ? { query: cleanArgs.query } : {}),
          preferMcp: cleanArgs.preferMcp === true,
          requireExplicitReadOnlyHint: true,
          ...(Array.isArray(cleanArgs.allowedMcpTools) ? { allowedMcpTools: cleanArgs.allowedMcpTools } : {}),
          vaultStore,
          ...federationPolicyOpts(),
          vaultMasterKey: env.VAULT_MASTER_KEY,
          fetchFn: safePublicFetch,
          selfHost: url.hostname,
        });
        if (mcpOut) return { status: mcpOut.status, body: mcpOut.body };
      }
      return asked(c, 'scrape', cleanArgs, effectiveUserId, principal);
    });
  };
}

/** Has a node do the work of `/v1/<name>` for a tool of the same name. */
async function asked(c: RouteContext, name: string, payload: object, userId: string, principal = 'client', more: Partial<NodeCall> = {}) {
  const out = await c.askNode({ path: `/v1/${name}`, payload, userId, source: `mcp-${name}:${principal}`, ...more } as NodeCall);
  return { status: out.status, body: { via: out.via, ...out.body } };
}

export function extractTool(c: RouteContext): NonNullable<McpServerDeps['executeExtract']> {
  return async ({ args, principal, userId }) => {
    const caller = callerOf(principal, userId);
    const run = () => asked(c, 'extract', args, caller, principal);
    return inPlaces(takeExtractPlaces(caller, args as { urls?: unknown }), EXTRACT_REFUSAL, run);
  };
}

export function interactTool(c: RouteContext): NonNullable<McpServerDeps['executeInteract']> {
  return async ({ args, principal = 'client', userId }) => {
    const caller = callerOf(principal, userId);
    const run = () => asked(c, 'interact', args, caller, principal, { principal });
    return inPlaces(takePlaces(INTERACT_LIMIT, caller), INTERACT_LIMIT.message, run);
  };
}

export function mapTool(c: RouteContext): NonNullable<McpServerDeps['executeMap']> {
  return async ({ args, principal, userId }) => {
    const caller = callerOf(principal, userId);
    return inPlaces(takePlaces(MAP_LIMIT, caller), MAP_LIMIT.message, () => asked(c, 'map', args, caller, principal));
  };
}
