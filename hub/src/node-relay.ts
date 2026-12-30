// The envelope in which this hub hands an API request to a node, and the one that the answer comes back in
// (internal/agent/relay.go). These only move bytes; the request is handled in Go on the node.
import { base64ToBytes, bytesToBase64, gunzip, readCapped } from './bytes';
import type { NodeFetch } from './node-fetch-log';

/** Matches the node's limits (internal/agent/relay.go). */
export const MAX_RELAY_REQUEST_BYTES = 4 << 20;
export const MAX_RELAY_REPLY_BYTES = 24 << 20; // gzip JSON envelope of a <= 16 MiB response, base64-encoded
export const RELAY_TIMEOUT_MS = 130_000; // node allows 120 s per request, plus the reply upload

/** Web searches a node may ask for while it answers one request. */
export const MAX_RELAY_SEARCHES = 40;

export interface RelayRequestBody {
  method: string;
  path: string;
  rawQuery?: string;
  headers: Record<string, string>;
  bodyB64?: string;
  /** The caller this hub authenticated. The node acts for them. */
  userId?: string;
  /** Keep no page, and name no stored page in the answer. */
  keepNothing?: boolean;
  /** The client the caller used. A browser session belongs to the caller and the client that opened it. */
  principal?: string;
  /** Send back each whole page that was read, for what only this hub can do with it. */
  wantPages?: boolean;
  /** This hub runs web searches for the request (`/agent/relay-search`): "serper" when it has that provider, else "any". */
  search?: 'serper' | 'any';
  /**
   * For a company profile. `places` is the Google Maps answer, which needs a key or connection only this hub has: absent
   * without Maps access, '' when nothing was found. `secContact` is the operator's contact for SEC EDGAR.
   */
  company?: { places?: string; secContact?: string };
  /** What official APIs that need a key answered this hub. `url` is the one the site's adapter asks, without the key. */
  officialApis?: Array<{ url: string; status: number; contentType?: string; body: string; truncated?: boolean }>;
  /** Answer only from the node's cache, or with the error `not_cached`. */
  onlyCached?: boolean;
  /** One part of a crawl. `state` is what the part before returned, and absent for the first. */
  crawl?: { state?: unknown; seconds: number };
  /** The sites whose robots.txt the owner lets this request ignore. Set only when the request asks to ignore it. */
  robotsBypassHosts?: string[];
  /** The node may keep text files over its byte cap on this hub, each up to this size. */
  largeFiles?: { maxBytes: number };
}

/** Which nodes may answer a relayed request. */
export interface RelayOptions {
  needsBrowser?: boolean;
  /** Only this node. */
  site?: string;
  /** Prefer the node with warm sticky affinity for this host (falls back to fleet order if busy/offline). */
  stickyHost?: string;
  /** The web searches this request needs are private to its caller. */
  privateSearches?: boolean;
  /** Whose private files `largeFiles` are. Absent for a public request of the owner. */
  largeFilesOf?: string;
}

export interface RelayReplyBody {
  status: number;
  headers?: Record<string, string>;
  bodyB64?: string;
  /** Artifacts this hub must store (`md:<sha256>` Markdown pages or 64-hex pre-gzipped raw text artifacts). */
  artifacts?: Array<{
    markdown?: string;
    rawGzipB64?: string;
    blobSha256?: string;
    contentSha256?: string;
    contentBytes?: number;
    private?: boolean;
  }>;
  /** The whole pages, when the request asked for them and they fit. */
  pages?: NodePage[];
  /** Pay ranges a jobs search read. */
  salaries?: unknown;
  /** What a catalog request read: the products as NDJSON, and their hashes. */
  catalog?: RelayCatalog;
  /** How each request to a site went. */
  fetches?: NodeFetch[];
  /** Which adapter answered and what it found, for this hub's trace. */
  trace?: Record<string, unknown>;
}

/** A page as a node read it: after redaction, before the query and maxChars. `url` is the one that was asked for. */
export interface NodePage {
  url: string;
  title?: string;
  markdown: string;
  contentState?: string;
}

export interface RelayCatalog {
  products: string;
  hashes: { products: Record<string, string>; variants: Record<string, string> };
}

/** The envelope of an API request; null when its body is larger than a node takes. */
export function relayEnvelope(path: string, payload: unknown): RelayRequestBody | null {
  const body = new TextEncoder().encode(JSON.stringify(payload));
  if (body.byteLength > MAX_RELAY_REQUEST_BYTES) return null;
  return { method: 'POST', path, headers: { accept: 'application/json', 'content-type': 'application/json' }, bodyB64: bytesToBase64(body) };
}

export function relayReplyError(reply: RelayReplyBody): string | null {
  if (!reply.bodyB64 || reply.bodyB64.length > 4096) return null;
  try {
    const parsed = JSON.parse(atob(reply.bodyB64)) as { error?: unknown };
    return typeof parsed.error === 'string' ? parsed.error : null;
  } catch {
    return null;
  }
}

/** Turns a node's relay reply into the caller's response. */
export function relayReplyToResponse(reply: RelayReplyBody): Response {
  const status = Number.isInteger(reply.status) && reply.status >= 200 && reply.status <= 599 ? reply.status : 502;
  const headers = new Headers();
  for (const [k, v] of Object.entries(reply.headers ?? {})) {
    if (typeof v === 'string' && !/[\r\n]/.test(v)) headers.set(k, v);
  }
  headers.set('x-edgefetch-relay', '1');
  let body: ReturnType<typeof base64ToBytes> | null = null;
  if (reply.bodyB64 !== undefined && reply.bodyB64 !== '') {
    if (typeof reply.bodyB64 !== 'string') {
      return Response.json(
        { ok: false, error: 'invalid_node_body' },
        { status: 502, headers: { 'x-edgefetch-relay': '1' } },
      );
    }
    try {
      body = base64ToBytes(reply.bodyB64);
    } catch {
      return Response.json(
        { ok: false, error: 'invalid_node_body' },
        { status: 502, headers: { 'x-edgefetch-relay': '1' } },
      );
    }
  }
  return new Response(status === 204 || status === 304 ? null : body, { status, headers });
}

export async function readGzipJson(request: Request, limit: number): Promise<unknown> {
  if (!request.body) throw new Error('empty_body');
  const packed = request.headers.get('content-encoding')?.toLowerCase() === 'gzip';
  return JSON.parse(new TextDecoder().decode(await readCapped(packed ? gunzip(request.body) : request.body, limit)));
}
