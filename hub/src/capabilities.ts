/** `/v1/capabilities`: what this hub can do with the bindings and keys it has. */
import type { OptionalStorageBindings } from './storage';

interface HubCapabilities {
  version: string;
  capabilities: Record<
    | 'fetch' | 'scrape' | 'extract' | 'map' | 'crawl' | 'interact' | 'mcp' | 'oauth'
    | 'artifacts' | 'tracking' | 'ingestWorkflow' | 'search' | 'webSearch' | 'webBotAuth',
    boolean
  >;
  searchProviders: string[];
}

type CapabilityEnv = OptionalStorageBindings & {
  SERPER_API_KEY?: string;
  BRAVE_API_KEY?: string;
  TAVILY_API_KEY?: string;
  SEARXNG_URL?: string;
  CLOUDFLARE_ACCOUNT_ID?: string;
  CLOUDFLARE_WEBSEARCH_API_TOKEN?: string;
  CERAMIC_API_KEY?: string;
  BOT_SIGNING_PRIVATE_KEY?: string;
  BOT_SIGNING_PUBLIC_KEY?: string;
};

export function buildCapabilities(env: CapabilityEnv, version: string): HubCapabilities {
  const cloudflareSearch =
    typeof env.AI?.websearch === 'function' ||
    (env.CLOUDFLARE_ACCOUNT_ID?.trim() && env.CLOUDFLARE_WEBSEARCH_API_TOKEN?.trim());
  const webProviders = Object.entries({
    serper: env.SERPER_API_KEY?.trim(),
    brave: env.BRAVE_API_KEY?.trim(),
    tavily: env.TAVILY_API_KEY?.trim(),
    searxng: env.SEARXNG_URL?.trim(),
    cloudflare: cloudflareSearch,
    ceramic: env.CERAMIC_API_KEY?.trim(),
  }).flatMap(([name, configured]) => (configured ? [name] : []));
  return {
    version,
    capabilities: {
      fetch: true,
      scrape: true,
      extract: true,
      map: true,
      crawl: Boolean(env.META),
      interact: true,
      mcp: true,
      oauth: true,
      artifacts: Boolean(env.ARTIFACTS),
      tracking: Boolean(env.META),
      ingestWorkflow: Boolean(env.INGEST),
      search: Boolean(env.SEARCH) || webProviders.length > 0,
      webSearch: webProviders.length > 0,
      webBotAuth: Boolean(env.BOT_SIGNING_PRIVATE_KEY?.trim() || env.BOT_SIGNING_PUBLIC_KEY?.trim()),
    },
    searchProviders: ['edge-map', ...(env.SEARCH ? ['d1-fts5'] : []), ...webProviders],
  };
}
