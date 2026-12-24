/** MCP tools that fetch and read pages. */
import { extractRefusal, inPlaces, INTERACT_LIMIT, MAP_LIMIT, SCRAPE_LIMIT, takeExtractPlaces, takePlaces } from '../../caller-limits';
import type { McpServerDeps } from '../../mcp-call';
import type { NodeCall } from '../../node-processing';
import { mayCallServers } from '../../oauth';
import { scrapeInPlace } from '../../scrape';
import type { RouteContext } from '../context';

export function fetchTool(c: RouteContext): NonNullable<McpServerDeps['executeFetch']> {
  return async ({ target, site, body, principal, userId, hydrateInline }) => {
    const release = takePlaces(SCRAPE_LIMIT, userId);
    const fetched = () =>
      c.executeHubFetch(target, body, site, `mcp:${principal}`, undefined, hydrateInline ?? true, undefined, undefined, true);
    const out = await inPlaces(release, SCRAPE_LIMIT.message, fetched);
    return 'bodyText' in out ? out : { status: out.status, via: 'hub', bodyText: JSON.stringify(out.body), retryAfter: '2' };
  };
}

export function scrapeTool(c: RouteContext): NonNullable<McpServerDeps['executeScrape']> {
  return async ({ args, principal, userId, scopes }) => {
    const { status, body } = await scrapeInPlace(
      c,
      args as Record<string, unknown>,
      userId,
      `mcp-scrape:${principal}`,
      scopes ? scopes.includes('mcp:call') : mayCallServers(),
    );
    return { status, body };
  };
}

/** Has a node do the work of `/v1/<name>` for a tool of the same name. */
async function asked(c: RouteContext, name: string, payload: object, userId: string, principal: string, more: Partial<NodeCall> = {}) {
  const t0 = Date.now();
  const out = await c.askNode({ path: `/v1/${name}`, payload, userId, source: `mcp-${name}:${principal}`, ...more } as NodeCall);
  return { status: out.status, body: { via: out.via, durationMs: Math.max(0, Date.now() - t0), ...out.body } };
}

export function extractTool(c: RouteContext): NonNullable<McpServerDeps['executeExtract']> {
  return async ({ args, principal, userId }) => {
    const run = () => asked(c, 'extract', args, userId, principal);
    return inPlaces(takeExtractPlaces(userId, args as { urls?: unknown }), extractRefusal(), run);
  };
}

export function interactTool(c: RouteContext): NonNullable<McpServerDeps['executeInteract']> {
  return async ({ args, principal, userId }) => {
    const run = () => asked(c, 'interact', args, userId, principal, { principal });
    return inPlaces(takePlaces(INTERACT_LIMIT, userId), INTERACT_LIMIT.message, run);
  };
}

export function mapTool(c: RouteContext): NonNullable<McpServerDeps['executeMap']> {
  return async ({ args, principal, userId }) => {
    return inPlaces(takePlaces(MAP_LIMIT, userId), MAP_LIMIT.message, () => asked(c, 'map', args, userId, principal));
  };
}
