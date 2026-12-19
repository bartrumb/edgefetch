/** The routes that a node answers: scrape, extract, interact, map and jobs. */
import { isPrivateRequestPayload } from '../caller-input';
import { countExtractPayloadUrls, EXTRACT_REFUSAL, INTERACT_LIMIT, MAP_LIMIT, SCRAPE_LIMIT, tryAcquireUserExtractSlots } from '../caller-limits';
import { tryScrapeViaConnectedMcp } from '../mcp-federation';
import { parseAllowedMcpTools } from '../mcp-vault';
import { callerRoute, refusal } from './caller-route';

export const handleScrape = callerRoute(
  { path: '/v1/scrape', methods: { POST: 'fetch' }, span: 'edgefetch.scrape', limit: SCRAPE_LIMIT },
  async (call, c) => {
    const { userId, principal, scopes } = call;
    // A browser session belongs to /v1/interact.
    const { interact: _interact, sessionId: _sessionId, ...payload } = call.payload;
    const { allowedMcpTools, preferMcp, useConnectedMcp } = payload;
    const mayCallMcp = !principal.startsWith('oauth:') || scopes.includes('mcp:call');
    if (!mayCallMcp && (preferMcp === true || useConnectedMcp === true || allowedMcpTools !== undefined)) {
      return refusal(403, 'insufficient_scope', 'Scope mcp:call is required to route scrape through connected MCP servers.');
    }
    if (allowedMcpTools !== undefined) {
      const tools = parseAllowedMcpTools(allowedMcpTools);
      if (!tools.ok) return refusal(400, tools.error, tools.message);
    }
    if (payload.auth || preferMcp === true || userId !== 'owner') payload.visibility = 'private';

    const pageUrl = typeof payload.url === 'string' ? payload.url.trim() : '';
    if (mayCallMcp && pageUrl && useConnectedMcp !== false) {
      const viaMcp = await tryScrapeViaConnectedMcp({
        userId,
        targetUrl: pageUrl,
        ...(typeof payload.query === 'string' ? { query: payload.query } : {}),
        preferMcp: preferMcp === true,
        requireExplicitReadOnlyHint: true,
        ...(allowedMcpTools !== undefined ? { allowedMcpTools: allowedMcpTools as readonly string[] } : {}),
        vaultStore: c.vaultStore,
        ...c.federationPolicyOpts(),
        vaultMasterKey: c.env.VAULT_MASTER_KEY,
        fetchFn: c.safePublicFetch,
        selfHost: c.url.hostname,
      });
      if (viaMcp) return { ...viaMcp, isPrivate: true };
    }
    const out = await c.askNode({ path: '/v1/scrape', payload, userId, source: `scrape:${principal}` });
    // `via` in the body as well as the header, matching the MCP scrape tool, for clients that read JSON only.
    return { ...out, body: { via: out.via, ...out.body }, isPrivate: isPrivateRequestPayload(payload, userId) };
  },
);

export const handleExtract = callerRoute(
  { path: '/v1/extract', methods: { POST: 'fetch' }, span: 'edgefetch.extract' },
  async ({ payload, userId, principal }, { askNode }) => {
    const { urls } = payload;
    const isValid = Array.isArray(urls) && urls.length > 0 && urls.length <= 20;
    const release = isValid ? tryAcquireUserExtractSlots(userId, countExtractPayloadUrls(payload)) : () => undefined;
    if (!release) return refusal(429, 'user_quota_exceeded', EXTRACT_REFUSAL);
    try {
      return await askNode({ path: '/v1/extract', payload, userId, source: `extract:${principal}` });
    } finally {
      release();
    }
  },
);

export const handleInteract = callerRoute(
  { path: '/v1/interact', methods: { POST: 'fetch' }, span: 'edgefetch.interact', limit: INTERACT_LIMIT },
  ({ payload, userId, principal }, { askNode }) =>
    askNode({ path: '/v1/interact', payload, userId, source: `interact:${principal}`, principal }),
);

export const handleMap = callerRoute(
  { path: '/v1/map', methods: { POST: 'fetch' }, span: 'edgefetch.map', limit: MAP_LIMIT },
  ({ payload, userId, principal }, { askNode }) => askNode({ path: '/v1/map', payload, userId, source: `map:${principal}` }),
);

export const handleJobs = callerRoute(
  { path: '/v1/jobs', methods: { POST: 'fetch' }, span: 'edgefetch.jobs', limit: SCRAPE_LIMIT },
  ({ payload, userId, principal }, { askNode }) => askNode({ path: '/v1/jobs', payload, userId, source: `jobs:${principal}` }),
);
