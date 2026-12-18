/** MCP tools that fetch and read pages. */
import {
  countExtractPayloadUrls,
  MAX_CONCURRENT_EXTRACT_URLS_PER_USER,
  MAX_CONCURRENT_EXTRACTS_PER_USER,
  MAX_CONCURRENT_MAPS_PER_USER,
  tryAcquireUserExtractSlots,
  tryAcquireUserMapSlot,
} from '../../caller-limits';
import type { McpServerDeps } from '../../mcp-call';
import { tryScrapeViaConnectedMcp } from '../../mcp-federation';
import { parseAllowedMcpTools, resolveCallerUserId } from '../../mcp-vault';
import { getActiveCallerAuthContext } from '../../oauth';
import { buildSessionCookieRejectedBody, findCallerCookieRejection, isPrivateRequestPayload } from '../../storage';
import type { RouteContext } from '../context';
import {
  inFlightInteractsByUser,
  inFlightScrapesByUser,
  MAX_CONCURRENT_INTERACTS_PER_USER,
  MAX_CONCURRENT_SCRAPES_PER_USER,
  tryAcquireUserConcurrencySlot,
} from '../quotas';

export function fetchTool(c: RouteContext): NonNullable<McpServerDeps['executeFetch']> {
  const { executeHubFetch } = c;

  return async ({ target, site, body, principal, hydrateInline }) => {
    const effectiveUserId = getActiveCallerAuthContext()?.userId ?? resolveCallerUserId({ principal });
    const releaseScrapeSlot = tryAcquireUserConcurrencySlot(
      inFlightScrapesByUser,
      effectiveUserId,
      MAX_CONCURRENT_SCRAPES_PER_USER,
    );
    if (!releaseScrapeSlot) {
      return {
        status: 429,
        via: 'hub',
        bodyText: JSON.stringify({
          ok: false,
          error: 'user_quota_exceeded',
          message: `Per-user concurrent scrape limit (${MAX_CONCURRENT_SCRAPES_PER_USER}) exceeded.`,
        }),
        retryAfter: '2',
      };
    }
    try {
      return await executeHubFetch(
        target,
        body,
        site,
        `mcp:${principal ?? 'client'}`,
        undefined,
        hydrateInline ?? true,
        undefined,
        undefined,
        true,
      );
    } finally {
      releaseScrapeSlot();
    }
  };
}

export function scrapeTool(c: RouteContext): NonNullable<McpServerDeps['executeScrape']> {
  const { vaultStore, federationPolicyOpts, env, safePublicFetch, url, askNode } = c;

  return async ({ args, principal, userId }) => {
    const activeAuth = getActiveCallerAuthContext();
    const effectivePrincipal = activeAuth?.principal ?? principal ?? '';
    const hasMcpCallScope = effectivePrincipal.startsWith('oauth:')
      ? Boolean(activeAuth?.scopes.includes('mcp:call'))
      : true;
    const effectiveUserId = userId ?? activeAuth?.userId ?? resolveCallerUserId({ principal });
    const { interact: _smuggledInteract, sessionId: _smuggledSessionId, ...cleanArgs } = args as Record<string, unknown>;
    const hasAllowedMcpToolsArg = cleanArgs.allowedMcpTools !== undefined;
    if (
      (cleanArgs.preferMcp === true || cleanArgs.useConnectedMcp === true || hasAllowedMcpToolsArg) &&
      !hasMcpCallScope
    ) {
      return {
        status: 403,
        body: {
          ok: false,
          error: 'insufficient_scope',
          message: 'Scope mcp:call is required to route scrape through connected MCP servers.',
        },
      };
    }
    if (hasAllowedMcpToolsArg) {
      const parsedAllowed = parseAllowedMcpTools(cleanArgs.allowedMcpTools);
      if (!parsedAllowed.ok) {
        return {
          status: 400,
          body: {
            ok: false,
            error: parsedAllowed.error,
            message: parsedAllowed.message,
          },
        };
      }
    }
    const releaseScrapeSlot = tryAcquireUserConcurrencySlot(
      inFlightScrapesByUser,
      effectiveUserId,
      MAX_CONCURRENT_SCRAPES_PER_USER,
    );
    if (!releaseScrapeSlot) {
      return {
        status: 429,
        body: {
          ok: false,
          error: 'user_quota_exceeded',
          message: `Per-user concurrent scrape limit (${MAX_CONCURRENT_SCRAPES_PER_USER}) exceeded.`,
        },
      };
    }
    try {
      const cookieRejection = findCallerCookieRejection(cleanArgs);
      if (cookieRejection.rejected) {
        return {
          status: 400,
          body: buildSessionCookieRejectedBody(isPrivateRequestPayload(cleanArgs, effectiveUserId)),
        };
      }
      if (cleanArgs.auth || cleanArgs.preferMcp === true || effectiveUserId !== 'owner') {
        cleanArgs.visibility = 'private';
      }
      if (
        hasMcpCallScope &&
        typeof cleanArgs.url === 'string' &&
        cleanArgs.url.trim() &&
        cleanArgs.useConnectedMcp !== false
      ) {
        const mcpOut = await tryScrapeViaConnectedMcp({
          userId: effectiveUserId,
          targetUrl: cleanArgs.url.trim(),
          ...(typeof cleanArgs.query === 'string' ? { query: cleanArgs.query } : {}),
          preferMcp: cleanArgs.preferMcp === true,
          requireExplicitReadOnlyHint: true,
          ...(hasAllowedMcpToolsArg
            ? { allowedMcpTools: cleanArgs.allowedMcpTools as ReadonlyArray<string> }
            : {}),
          vaultStore,
          ...federationPolicyOpts(),
          vaultMasterKey: env.VAULT_MASTER_KEY,
          fetchFn: safePublicFetch,
          selfHost: url.hostname,
        });
        if (mcpOut) return { status: mcpOut.status, body: mcpOut.body };
      }
      const out = await askNode({ path: '/v1/scrape', payload: cleanArgs, userId: effectiveUserId, source: `mcp-scrape:${principal ?? 'client'}` });
      return { status: out.status, body: { via: out.via, ...out.body } };
    } finally {
      releaseScrapeSlot();
    }
  };
}

export function extractTool(c: RouteContext): NonNullable<McpServerDeps['executeExtract']> {
  const { askNode } = c;

  return async ({ args, principal, userId }) => {
    const effectiveUserId = userId ?? getActiveCallerAuthContext()?.userId ?? resolveCallerUserId({ principal });
    const argsObj = args as Record<string, unknown>;
    const hasInvalidUrls =
      !Array.isArray(argsObj.urls) || argsObj.urls.length === 0 || argsObj.urls.length > 20;
    const releaseExtractSlots = hasInvalidUrls
      ? () => undefined
      : tryAcquireUserExtractSlots(effectiveUserId, countExtractPayloadUrls(argsObj));
    if (!releaseExtractSlots) {
      return {
        status: 429,
        body: {
          ok: false,
          error: 'user_quota_exceeded',
          message: `Per-user concurrent extract limit (${MAX_CONCURRENT_EXTRACTS_PER_USER} requests / ${MAX_CONCURRENT_EXTRACT_URLS_PER_USER} URLs) exceeded.`,
        },
      };
    }
    try {
      const out = await askNode({ path: '/v1/extract', payload: args, userId: effectiveUserId, source: `mcp-extract:${principal ?? 'client'}` });
      return { status: out.status, body: { via: out.via, ...out.body } };
    } finally {
      releaseExtractSlots();
    }
  };
}

export function interactTool(c: RouteContext): NonNullable<McpServerDeps['executeInteract']> {
  const { askNode } = c;

  return async ({ args, principal, userId }) => {
    const effectiveUserId = userId ?? getActiveCallerAuthContext()?.userId ?? resolveCallerUserId({ principal });
    const releaseInteractSlot = tryAcquireUserConcurrencySlot(
      inFlightInteractsByUser,
      effectiveUserId,
      MAX_CONCURRENT_INTERACTS_PER_USER,
    );
    if (!releaseInteractSlot) {
      return {
        status: 429,
        body: {
          ok: false,
          error: 'user_quota_exceeded',
          message: `Per-user concurrent interact limit (${MAX_CONCURRENT_INTERACTS_PER_USER}) exceeded.`,
        },
      };
    }
    try {
      const out = await askNode({ path: '/v1/interact', payload: args, userId: effectiveUserId, source: `mcp-interact:${principal ?? 'client'}`, principal: principal ?? 'client' });
      return { status: out.status, body: { via: out.via, ...out.body } };
    } finally {
      releaseInteractSlot();
    }
  };
}

export function mapTool(c: RouteContext): NonNullable<McpServerDeps['executeMap']> {
  const { askNode } = c;

  return async ({ args, principal, userId }) => {
    const effectiveUserId = userId ?? getActiveCallerAuthContext()?.userId ?? resolveCallerUserId({ principal });
    const releaseMapSlot = tryAcquireUserMapSlot(effectiveUserId);
    if (!releaseMapSlot) {
      return {
        status: 429,
        body: {
          ok: false,
          error: 'user_quota_exceeded',
          message: `Per-user concurrent map limit (${MAX_CONCURRENT_MAPS_PER_USER}) exceeded.`,
        },
      };
    }
    try {
      const out = await askNode({ path: '/v1/map', payload: args, userId: effectiveUserId, source: `mcp-map:${principal ?? 'client'}` });
      return { status: out.status, body: { via: out.via, ...out.body } };
    } finally {
      releaseMapSlot();
    }
  };
}
