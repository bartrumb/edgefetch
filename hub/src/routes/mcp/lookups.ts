/** MCP tools that look something up: search, jobs, company, salaries and catalog. */
import { inPlaces, SCRAPE_LIMIT, takePlaces } from '../../caller-limits';
import { executeCatalogCall } from '../../catalog';
import type { McpServerDeps } from '../../mcp-call';
import type { OptionalStorageBindings } from '../../storage';
import { executeSearchCall } from '../../web-search';
import type { RouteContext } from '../context';
import { makeVerticalExecutors } from '../vertical-executors';

export function searchTool(c: RouteContext): NonNullable<McpServerDeps['executeSearch']> {
  const { env, url, askNode, dispatchAcrossShards } = c;

  return async ({ args, principal, userId, scopes }) => {
    const out = await executeSearchCall({
      payload: args,
      env,
      source: `mcp-search:${principal}`,
      directSurface: true,
      callerScopes: scopes,
      userId,
      askNode,
      selfHost: url.hostname,
      ...(env.AGENT_HUB ? { dispatchFetch: (raw, trace, policy) => dispatchAcrossShards(raw, trace, undefined, policy) } : {}),
    });
    return { status: out.status, body: { via: out.via, ...out.body } };
  };
}

export function jobsTool(c: RouteContext): NonNullable<McpServerDeps['executeJobs']> {
  const { askNode } = c;

  return async ({ args, principal, userId }) => {
    const t0 = Date.now();
    const out = await inPlaces(takePlaces(SCRAPE_LIMIT, userId), SCRAPE_LIMIT.message, () =>
      askNode({ path: '/v1/jobs', payload: args, userId, source: `mcp-jobs:${principal}` }),
    );
    const via = 'via' in out && typeof out.via === 'string' ? { via: out.via } : {};
    return { status: out.status, body: { ...via, durationMs: Math.max(0, Date.now() - t0), ...out.body } };
  };
}

export function companyTool(c: RouteContext): NonNullable<McpServerDeps['executeCompany']> {
  return async ({ args, principal, userId }) => {
    return inPlaces(takePlaces(SCRAPE_LIMIT, userId), SCRAPE_LIMIT.message, () =>
      makeVerticalExecutors(c, `mcp:${principal}`, userId).company(args),
    );
  };
}

export function salariesTool(c: RouteContext): NonNullable<McpServerDeps['executeSalaries']> {
  return async ({ args, principal, userId }) => {
    const t0 = Date.now();
    const out = await inPlaces(takePlaces(SCRAPE_LIMIT, userId), SCRAPE_LIMIT.message, () =>
      makeVerticalExecutors(c, `mcp:${principal}`, userId).salaries(args),
    );
    return { status: out.status, body: { via: 'hub', durationMs: Math.max(0, Date.now() - t0), ...out.body } };
  };
}

export function catalogTool(c: RouteContext): NonNullable<McpServerDeps['executeCatalog']> {
  const { env, url, trackedCtx } = c;

  return async ({ args, principal, userId }) => {
    return await executeCatalogCall({
      payload: args,
      env: env as unknown as OptionalStorageBindings & Record<string, unknown>,
      askNode: c.askNode,
      source: `mcp-catalog:${principal}`,
      selfHost: url.hostname,
      principal,
      userId,
      ...(trackedCtx?.waitUntil ? { ctx: { waitUntil: (p: Promise<unknown>) => trackedCtx.waitUntil(p) } } : {}),
    });
  };
}
