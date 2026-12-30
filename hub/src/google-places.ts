/** Asks Google Maps for the headquarters of a company. What to ask is decided in Go (`internal/company`). */
import { readTextCapped } from './bytes';
import type { QueryMcpCallInput } from './mcp-federation';
import type { QueryMcpCallOutput } from './mcp-sanitize';
import { callCoreWasm } from './wasm-bridge';

const PLACES_TIMEOUT_MS = 10_000;
const MAX_PLACES_BYTES = 2 * 1024 * 1024;

/** `company.PlacesRequest` */
interface PlacesRequest {
  query: string;
  url: string;
  fieldMask: string;
  body: string;
}

interface PlacesSources {
  /** Asks the servers that the caller connected. A connected Google Maps goes before the hub's own key. */
  askConnected?: ((input: QueryMcpCallInput) => Promise<QueryMcpCallOutput>) | undefined;
  /** The hub's own key. Google bills its project. */
  apiKey: string;
  fetchFn: typeof fetch;
}

/** The answer of Google Maps as JSON text, or '' when there is none. */
export async function findCompanyPlaces(
  company: { name?: unknown; domain?: unknown; includePlaces?: unknown },
  sources: PlacesSources,
): Promise<string> {
  const { askConnected, apiKey, fetchFn } = sources;
  try {
    const { name, domain, includePlaces } = company;
    const { request, server } = callCoreWasm<{ request: PlacesRequest | null; server: string }>('company_places_request', {
      name,
      domain,
      includePlaces,
    });
    if (!request) return '';
    const connected = askConnected && (await askMapsServer(request.query, server, askConnected).catch(() => ''));
    return connected || (apiKey ? await askPlacesApi(request, apiKey, fetchFn) : '');
  } catch {
    return ''; // The company is looked up without its places.
  }
}

async function askMapsServer(query: string, server: string, ask: NonNullable<PlacesSources['askConnected']>): Promise<string> {
  const listed = await ask({ action: 'list_tools', server });
  if (listed.status !== 200) return '';
  const { call } = callCoreWasm<{ call: QueryMcpCallInput | null }>('company_places_call', { tools: listed.body.tools, query });
  const found = call && (await ask(call));
  return found?.status === 200 ? JSON.stringify(found.body.result ?? found.body) : '';
}

async function askPlacesApi({ url, fieldMask, body }: PlacesRequest, apiKey: string, fetchFn: typeof fetch): Promise<string> {
  const response = await fetchFn(url, {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'user-agent': 'EdgeFetch (bot@edgefetch.dev)', 'x-goog-api-key': apiKey, 'x-goog-fieldmask': fieldMask },
    body,
    redirect: 'manual',
    signal: AbortSignal.timeout(PLACES_TIMEOUT_MS),
  });
  if (response.ok) return readTextCapped(response, MAX_PLACES_BYTES);
  await response.body?.cancel().catch(() => undefined);
  return '';
}
