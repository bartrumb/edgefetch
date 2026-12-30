/** Reads a page for a caller of `/v1/scrape`, the MCP `scrape` tool or `/v2/scrape`. */
import { inPlaces, SCRAPE_LIMIT, takePlaces } from './caller-limits';
import { tryScrapeViaConnectedMcp } from './mcp-federation';
import type { NodeAnswer } from './node-processing';
import type { RouteContext } from './routes/context';
import { callCoreWasm, WasmInputBudgetExceededError } from './wasm-bridge';

type Json = Record<string, unknown>;

/** `noderequest.Scrape` */
interface Scrape {
  refusal?: { status: number; body: Json };
  payload: Json;
  private: boolean;
  server?: { targetUrl: string; query: string; preferMcp: boolean; allowedMcpTools: string[] };
}

type ScrapeContext = Pick<RouteContext, 'askNode' | 'url'> &
  Partial<Pick<RouteContext, 'vaultStore' | 'federationPolicyOpts' | 'safePublicFetch'>> & { env: { VAULT_MASTER_KEY?: string } };
type ScrapeAnswer = Pick<NodeAnswer, 'status' | 'body'> & { via?: string; retryAfter?: string; isPrivate?: boolean };

/** Has one of the caller's connected servers read the page, if one covers the site, and a node otherwise. */
export async function scrapePage(
  c: ScrapeContext,
  payload: Json,
  userId: string,
  source: string,
  canCallServers: boolean,
): Promise<ScrapeAnswer> {
  let opened: Scrape;
  try {
    opened = callCoreWasm<Scrape>('scrape_open', { payload, userId, mayCallServers: canCallServers });
  } catch (err) {
    if (err instanceof WasmInputBudgetExceededError) {
      return {
        status: 413,
        body: { ok: false, error: 'payload_too_large', message: err.message },
        isPrivate: userId !== 'owner' || payload.visibility === 'private',
      };
    }
    throw err;
  }
  if (opened.refusal) return { ...opened.refusal, isPrivate: opened.private };
  const viaServer =
    canCallServers &&
    opened.server &&
    c.vaultStore &&
    (await tryScrapeViaConnectedMcp({
      ...opened.server,
      mayCallServers: canCallServers,
      userId,
      vaultStore: c.vaultStore,
      ...c.federationPolicyOpts?.(),
      vaultMasterKey: c.env.VAULT_MASTER_KEY,
      fetchFn: c.safePublicFetch,
      selfHost: c.url.hostname,
    }));
  if (viaServer) return { ...viaServer, isPrivate: true };
  const out = await c.askNode({ path: '/v1/scrape', payload: opened.payload, userId, source });
  // `via` is in the body too, for clients that read JSON only.
  return { ...out, body: { via: out.via, ...out.body }, isPrivate: opened.private };
}

/** The same within the caller's limit. */
export const scrapeInPlace = (...args: Parameters<typeof scrapePage>): Promise<ScrapeAnswer> =>
  inPlaces(takePlaces(SCRAPE_LIMIT, args[2]), SCRAPE_LIMIT.message, () => scrapePage(...args));
