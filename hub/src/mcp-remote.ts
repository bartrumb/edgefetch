/**
 * Speaks JSON-RPC with a remote MCP server: over Streamable HTTP, or over the older HTTP+SSE transport when that is all
 * a server has. Requests stay on the server's pinned origin and within one time and byte budget.
 */
import { isSafePublicHttpsUrl } from './mcp-registry';
import {
  callReplyMeta,
  sanitizeCallReply,
  sanitizeConnectorText,
  sanitizeRemoteMcpToolDefs,
  type QueryMcpCallOutput,
  type ToolCallContext,
} from './mcp-sanitize';
import type { CachedMcpToolSchema, VaultSecretPayload } from './mcp-vault';
import { sanitizeUrlForSpan, withOptionalSpan, type RequestTracer } from './otel';
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

export const REMOTE_MCP_TIMEOUT_MS = 25_000;
const MAX_REMOTE_MCP_RESPONSE_BYTES = 4 * 1024 * 1024;

export type McpTransport = 'streamable-http' | 'sse';

/** One exchange with a server: where it is, how to sign in, and the time and bytes that are left. */
export interface RemoteMcpExchange {
  url: string;
  /** Lower-case origin that every request, redirect and message endpoint must have. */
  origin: string;
  transport: McpTransport;
  secret: VaultSecretPayload | null;
  fetchFn: typeof fetch;
  selfHost?: string;
  tracer?: RequestTracer | null;
  deadlineAt: number;
  remainingBytes: number;
}

export function startRemoteMcpExchange(
  params: Omit<RemoteMcpExchange, 'deadlineAt' | 'remainingBytes'> & { timeoutMs?: number },
): RemoteMcpExchange {
  const { timeoutMs = REMOTE_MCP_TIMEOUT_MS, ...server } = params;
  return {
    ...server,
    deadlineAt: Date.now() + Math.min(REMOTE_MCP_TIMEOUT_MS, Math.max(500, timeoutMs)),
    remainingBytes: MAX_REMOTE_MCP_RESPONSE_BYTES,
  };
}

export interface RemoteMcpFailure {
  ok: false;
  status: number;
  error: string;
  message: string;
  /** The server refused the credentials. */
  isUnauthorized?: boolean;
}

export interface RemoteMcpReply {
  ok: true;
  rpc: Record<string, unknown> | null;
  /** The cleaned answer, when the request was a tool call. */
  call?: QueryMcpCallOutput;
  /** The server wants a session before it runs tools. */
  needsSessionInit?: boolean;
  sessionId?: string;
}

interface RpcRequest {
  id?: string;
  method: string;
  params?: Record<string, unknown>;
}

interface RpcOptions {
  sessionId?: string;
  timeoutMs?: number;
  /** Set for tools/call: the reply is cleaned while it is parsed. */
  call?: ToolCallContext;
  /** Report a "no session" error as `needsSessionInit`. */
  mayStartSession?: boolean;
}

export const INITIALIZE_RPC: RpcRequest = {
  id: 'ef-init-1',
  method: 'initialize',
  params: {
    protocolVersion: '2025-03-26',
    capabilities: {},
    clientInfo: { name: 'edgefetch-hub', version: '2.9.3' },
  },
};

const failure = (status: number, error: string, message: string): RemoteMcpFailure => ({ ok: false, status, error, message });
const timedOut = () => failure(504, 'remote_mcp_timeout', 'Remote MCP exchange timed out');
const tooLarge = () => failure(502, 'remote_mcp_response_too_large', 'Remote MCP response exceeded the 4 MiB limit of an exchange');
const redirectBlocked = (message: string) => failure(502, 'remote_mcp_redirect_blocked', message);

function connectionFailure(x: RemoteMcpExchange, err: unknown): RemoteMcpFailure {
  const raw = err instanceof Error ? err.message : String(err);
  if (/timeout|aborted/i.test(raw)) return timedOut();
  const message = sanitizeConnectorText(raw, 240, x.origin, x.secret).text || 'Remote MCP request failed';
  return failure(502, 'remote_mcp_unreachable', message);
}

const discard = (response: Response) => response.body?.cancel().catch(() => undefined);

async function send(
  x: RemoteMcpExchange,
  url: string,
  rpc: RpcRequest | null,
  opts: Pick<RpcOptions, 'sessionId' | 'timeoutMs'> = {},
): Promise<{ ok: true; response: Response } | RemoteMcpFailure> {
  const remainingMs = Math.min(opts.timeoutMs ?? Infinity, x.deadlineAt - Date.now());
  if (remainingMs <= 25) return timedOut();
  const built = callCoreWasm<{ ok: boolean; headers?: Record<string, string>; error?: string }>('mcp_fed_build_outbound_headers', {
    secret: x.secret,
    targetOrigin: x.origin,
    sessionId: opts.sessionId ?? '',
  });
  if (!built.ok || !built.headers) return failure(502, 'origin_pin_violation', built.error ?? 'Origin pin violation');
  const headers = new Headers(built.headers);
  if (!rpc) {
    headers.delete('content-type');
    headers.set('accept', 'text/event-stream');
  }
  // Called on its own: the Worker's fetch throws when it is called as a method of another object.
  const { fetchFn } = x;
  let response: Response;
  try {
    response = await fetchFn(url, {
      method: rpc ? 'POST' : 'GET',
      headers,
      ...(rpc ? { body: JSON.stringify({ jsonrpc: '2.0', ...rpc }) } : {}),
      redirect: 'manual',
      signal: AbortSignal.timeout(Math.max(50, remainingMs)),
    });
  } catch (err) {
    return connectionFailure(x, err);
  }
  if (response.status === 401) {
    await discard(response);
    return {
      ...failure(401, 'remote_mcp_unauthorized', 'Remote MCP server rejected credentials (HTTP 401 Unauthorized)'),
      isUnauthorized: true,
    };
  }
  return { ok: true, response };
}

export async function readBoundedText(
  response: Response,
  maxBytes: number,
): Promise<{ ok: true; text: string; byteLength: number } | { ok: false; error: 'too_large' | 'read_error' }> {
  const declared = Number(response.headers.get('content-length')?.trim() || 0);
  if (!(declared >= 0 && declared <= maxBytes)) {
    await discard(response);
    return { ok: false, error: 'too_large' };
  }
  if (!response.body) return { ok: true, text: '', byteLength: 0 };
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let text = '';
  let byteLength = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) return { ok: true, text: text + decoder.decode(), byteLength };
      byteLength += value.byteLength;
      if (byteLength > maxBytes) {
        await reader.cancel().catch(() => undefined);
        return { ok: false, error: 'too_large' };
      }
      text += decoder.decode(value, { stream: true });
    }
  } catch {
    await reader.cancel().catch(() => undefined);
    return { ok: false, error: 'read_error' };
  }
}

/** Finds the message that answers a request in a response body. Null when there is none. */
function readReply(
  x: RemoteMcpExchange,
  response: Response,
  text: string,
  id: string,
  opts: RpcOptions,
): RemoteMcpReply | RemoteMcpFailure | null {
  const meta = { contentType: response.headers.get('content-type') ?? '', expectedId: id };
  const tooDeep = () => failure(502, 'remote_mcp_invalid_jsonrpc', 'Remote MCP JSON response exceeded maximum nesting depth');
  if (!opts.call) {
    const read = callCoreWasmRaw<{ found: boolean; depthExceeded: boolean; rpc?: Record<string, unknown> }>(
      'mcp_fed_parse_remote_rpc',
      meta,
      text,
    );
    if (read.depthExceeded) return tooDeep();
    return read.found && read.rpc ? { ok: true, rpc: read.rpc } : null;
  }
  const read = callCoreWasmRaw<{
    found: boolean;
    depthExceeded?: boolean;
    needsSessionInit?: boolean;
    status: number;
    body: Record<string, unknown>;
  }>(
    'mcp_fed_parse_and_sanitize_call_result',
    { ...meta, allowSessionRetry: opts.mayStartSession === true, ...callReplyMeta(opts.call, x.secret, x.selfHost) },
    text,
  );
  if (read.depthExceeded) return tooDeep();
  if (!read.found) return null;
  if (read.needsSessionInit) return { ok: true, rpc: null, needsSessionInit: true };
  return { ok: true, rpc: null, call: { status: read.status, body: read.body } };
}

function redirectTarget(x: RemoteMcpExchange, from: string, location: string | null): string | null {
  if (!location?.trim() || !URL.canParse(location.trim(), from)) return null;
  const check = isSafePublicHttpsUrl(new URL(location.trim(), from).toString(), x.selfHost);
  return check.ok && check.origin === x.origin ? check.normalized : null;
}

const rpcSpan = <T>(x: RemoteMcpExchange, rpc: RpcRequest, transport: McpTransport, run: () => Promise<T>): Promise<T> =>
  withOptionalSpan(
    x.tracer,
    'edgefetch.mcp.rpc',
    { 'mcp.rpc_method': rpc.method, 'mcp.transport': transport, 'url.full': sanitizeUrlForSpan(x.origin) },
    run,
  );

/** Sends one request over Streamable HTTP. Null means that the server has only the older transport (404 or 405). */
async function sendOverHttp(
  x: RemoteMcpExchange,
  rpc: RpcRequest,
  opts: RpcOptions,
): Promise<RemoteMcpReply | RemoteMcpFailure | null> {
  let url = x.url;
  for (let redirects = 0; ; redirects++) {
    const sent = await send(x, url, rpc, opts);
    if (!sent.ok) return sent;
    const { response } = sent;
    const { status } = response;

    if (status >= 300 && status < 400) {
      await discard(response);
      const next = redirects === 0 && (status === 307 || status === 308) ? redirectTarget(x, url, response.headers.get('location')) : null;
      if (!next) return redirectBlocked(`Blocked HTTP ${status} redirect from remote MCP endpoint`);
      url = next;
      continue;
    }
    if ((status === 404 || status === 405) && redirects === 0) {
      await discard(response);
      return null;
    }

    const sessionId = response.headers.get('mcp-session-id')?.trim() || opts.sessionId;
    const session = sessionId ? { sessionId } : {};
    if (rpc.id === undefined || status === 202 || status === 204) {
      await discard(response);
      return { ok: true, rpc: null, ...session };
    }
    const body = await readBoundedText(response, Math.max(1, x.remainingBytes));
    if (!body.ok) {
      return body.error === 'too_large'
        ? tooLarge()
        : failure(502, 'remote_mcp_read_error', 'Failed reading downstream MCP response stream');
    }
    x.remainingBytes -= body.byteLength;
    const reply = readReply(x, response, body.text, rpc.id, opts);
    if (reply) return reply.ok ? { ...reply, ...session } : reply;
    return response.ok
      ? failure(502, 'remote_mcp_invalid_jsonrpc', 'Remote MCP server did not return a valid JSON-RPC 2.0 response matching request id')
      : failure(502, 'remote_mcp_http_error', `Remote MCP server returned HTTP ${status}`);
  }
}

/** The URL in an `endpoint` event. The last block counts only once the stream has ended. */
function sseEndpoint(text: string, ended: boolean): string | undefined {
  const blocks = text.replace(/\r\n/g, '\n').split('\n\n');
  for (const block of ended ? blocks : blocks.slice(0, -1)) {
    const lines = block.split('\n');
    const event = lines.filter((line) => line.startsWith('event:')).at(-1)?.slice(6).trim().toLowerCase();
    if (event !== 'endpoint') continue;
    return lines
      .filter((line) => line.startsWith('data:'))
      .map((line) => line.slice(5).trimStart())
      .join('\n')
      .trim();
  }
  return undefined;
}

export function parseSseJsonRpcResponse(sseText: string, expectedId: string | number): Record<string, unknown> | null {
  if (!sseText) return null;
  return callCoreWasmRaw<{ rpc: Record<string, unknown> | null }>('mcp_fed_parse_sse_rpc', { expectedId }, sseText).rpc;
}

/** The older transport: one event stream stays open for the replies, and requests go to the address it names. */
class LegacySseSession {
  private readonly x: RemoteMcpExchange;
  private readonly reader: ReadableStreamDefaultReader<Uint8Array>;
  private readonly decoder = new TextDecoder();
  private text = '';
  private ended = false;
  private endpoint = '';

  private constructor(x: RemoteMcpExchange, body: ReadableStream<Uint8Array>) {
    this.x = x;
    this.reader = body.getReader();
  }

  static async open(x: RemoteMcpExchange): Promise<{ ok: true; session: LegacySseSession } | RemoteMcpFailure> {
    const sent = await send(x, x.url, null);
    if (!sent.ok) return sent;
    if (!sent.response.ok || !sent.response.body) {
      await discard(sent.response);
      return failure(502, 'remote_mcp_http_error', `Legacy MCP SSE endpoint returned HTTP ${sent.response.status}`);
    }
    const session = new LegacySseSession(x, sent.response.body);
    const problem = await session.readEndpoint();
    if (!problem) return { ok: true, session };
    await session.close();
    return problem;
  }

  private async readEndpoint(): Promise<RemoteMcpFailure | null> {
    let endpoint = sseEndpoint(this.text, this.ended);
    while (endpoint === undefined && !this.ended) {
      const problem = await this.readMore();
      if (problem) return problem;
      endpoint = sseEndpoint(this.text, this.ended);
    }
    if (!endpoint || !URL.canParse(endpoint, this.x.url)) {
      return failure(502, 'remote_mcp_invalid_sse', 'Legacy MCP SSE stream did not name a message endpoint');
    }
    const check = isSafePublicHttpsUrl(new URL(endpoint, this.x.url).toString(), this.x.selfHost);
    if (!check.ok || check.origin !== this.x.origin) {
      return redirectBlocked('Blocked cross-origin or non-public SSE message endpoint');
    }
    this.endpoint = check.normalized;
    return null;
  }

  private async readMore(): Promise<RemoteMcpFailure | null> {
    if (Date.now() >= this.x.deadlineAt) return timedOut();
    let chunk: ReadableStreamReadResult<Uint8Array>;
    try {
      chunk = await this.reader.read();
    } catch (err) {
      return connectionFailure(this.x, err);
    }
    if (chunk.done) {
      this.text += this.decoder.decode();
      this.ended = true;
      return null;
    }
    this.x.remainingBytes -= chunk.value.byteLength;
    if (this.x.remainingBytes <= 0) return tooLarge();
    this.text += this.decoder.decode(chunk.value, { stream: true });
    return null;
  }

  request(rpc: RpcRequest, opts: RpcOptions = {}): Promise<RemoteMcpReply | RemoteMcpFailure> {
    return rpcSpan(this.x, rpc, 'sse', () => this.exchange(rpc, opts));
  }

  private async exchange(rpc: RpcRequest, opts: RpcOptions): Promise<RemoteMcpReply | RemoteMcpFailure> {
    const { x } = this;
    const sent = await send(x, this.endpoint, rpc, opts);
    if (!sent.ok) return sent;
    const { response } = sent;
    if (response.status >= 300 && response.status < 400) {
      await discard(response);
      return redirectBlocked(`Blocked HTTP ${response.status} redirect on legacy SSE message endpoint`);
    }
    if (rpc.id === undefined) {
      await discard(response);
      return { ok: true, rpc: null };
    }
    // Most servers answer 202 and reply on the stream. Some put the reply in the response.
    const body = await readBoundedText(response, Math.max(1, x.remainingBytes));
    if (body.ok && body.text.trim()) {
      x.remainingBytes -= body.byteLength;
      const reply = readReply(x, response, body.text, rpc.id, { ...(opts.call ? { call: opts.call } : {}) });
      if (reply?.ok) return reply;
    }
    if (!response.ok) return failure(502, 'remote_mcp_http_error', `Legacy MCP message endpoint returned HTTP ${response.status}`);

    for (;;) {
      const found = parseSseJsonRpcResponse(this.text, rpc.id);
      if (found) {
        return { ok: true, rpc: found, ...(opts.call ? { call: sanitizeCallReply(found, opts.call, x.secret, x.selfHost) } : {}) };
      }
      if (this.ended) {
        return failure(502, 'remote_mcp_invalid_jsonrpc', 'Legacy MCP SSE stream closed before returning matching JSON-RPC response');
      }
      const problem = await this.readMore();
      if (problem) return problem;
    }
  }

  async close(): Promise<void> {
    await this.reader.cancel().catch(() => undefined);
  }
}

async function inLegacySession<T>(
  x: RemoteMcpExchange,
  run: (session: LegacySseSession) => Promise<T>,
): Promise<T | RemoteMcpFailure> {
  const opened = await LegacySseSession.open(x);
  if (!opened.ok) return opened;
  try {
    return await run(opened.session);
  } finally {
    await opened.session.close();
  }
}

export async function sendRemoteMcpRpc(
  x: RemoteMcpExchange,
  rpc: RpcRequest,
  opts: RpcOptions = {},
): Promise<RemoteMcpReply | RemoteMcpFailure> {
  if (x.transport !== 'sse') {
    const reply = await rpcSpan(x, rpc, 'streamable-http', () => sendOverHttp(x, rpc, opts));
    if (reply) return reply;
  }
  return inLegacySession(x, (session) => session.request(rpc, opts));
}

export interface RemoteMcpToolList {
  ok: true;
  tools: CachedMcpToolSchema[];
  serverInfo?: { name?: string; version?: string };
  promptInjectionScrubbed: boolean;
}

const objectOrEmpty = (v: unknown): Record<string, unknown> =>
  v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : {};

function rpcError(x: RemoteMcpExchange, reply: RemoteMcpReply, method: string): RemoteMcpFailure | null {
  if (!reply.rpc?.error) return null;
  const raw = String(objectOrEmpty(reply.rpc.error).message ?? `${method} failed`);
  return failure(502, 'remote_mcp_rpc_error', sanitizeConnectorText(raw, 240, x.origin, x.secret).text);
}

/** Finishes the handshake that `initialized` began, and lists the tools. */
async function listAfterInitialize(
  x: RemoteMcpExchange,
  initialized: RemoteMcpReply | RemoteMcpFailure,
  notifyServer: boolean,
  request: (rpc: RpcRequest, timeoutMs?: number) => Promise<RemoteMcpReply | RemoteMcpFailure>,
): Promise<RemoteMcpToolList | RemoteMcpFailure> {
  if (!initialized.ok) return initialized;
  const refused = rpcError(x, initialized, 'initialize');
  if (refused) return refused;
  if (notifyServer) await request({ method: 'notifications/initialized' }, 5_000);

  const listed = await request({ id: 'ef-tools-1', method: 'tools/list', params: {} });
  if (!listed.ok) return listed;
  const listError = rpcError(x, listed, 'tools/list');
  if (listError) return listError;

  const { tools, promptInjectionScrubbed, oversizedRejected } = sanitizeRemoteMcpToolDefs(
    objectOrEmpty(listed.rpc?.result).tools,
    x.origin,
  );
  if (oversizedRejected) return failure(502, 'remote_mcp_schema_too_large', 'The tools/list answer of the server is too large');

  const info = objectOrEmpty(objectOrEmpty(initialized.rpc?.result).serverInfo);
  const clean = (v: unknown, maxChars: number) =>
    typeof v === 'string' ? sanitizeConnectorText(v, maxChars, x.origin, x.secret).text : undefined;
  const name = clean(info.name, 120);
  const version = clean(info.version, 48);
  return {
    ok: true,
    tools,
    ...(name || version ? { serverInfo: { ...(name ? { name } : {}), ...(version ? { version } : {}) } } : {}),
    promptInjectionScrubbed,
  };
}

export async function listRemoteMcpTools(x: RemoteMcpExchange): Promise<RemoteMcpToolList | RemoteMcpFailure> {
  if (x.transport !== 'sse') {
    const initialized = await rpcSpan(x, INITIALIZE_RPC, 'streamable-http', () => sendOverHttp(x, INITIALIZE_RPC, {}));
    if (initialized) {
      const session = initialized.ok && initialized.sessionId ? { sessionId: initialized.sessionId } : {};
      return listAfterInitialize(x, initialized, 'sessionId' in session, (rpc, timeoutMs) =>
        sendRemoteMcpRpc(x, rpc, { ...session, ...(timeoutMs ? { timeoutMs } : {}) }),
      );
    }
  }
  return inLegacySession(x, async (session) =>
    listAfterInitialize(x, await session.request(INITIALIZE_RPC), true, (rpc, timeoutMs) =>
      session.request(rpc, timeoutMs ? { timeoutMs } : {}),
    ),
  );
}

/** Checks a server's address and lists its tools, before or after it is connected. */
export async function testAndListRemoteMcpTools(params: {
  remoteUrl: string;
  secret: VaultSecretPayload | null;
  transport?: McpTransport;
  fetchFn?: typeof fetch;
  selfHost?: string;
  timeoutMs?: number;
  tracer?: RequestTracer | null;
}): Promise<RemoteMcpToolList | RemoteMcpFailure> {
  const check = isSafePublicHttpsUrl(params.remoteUrl, params.selfHost);
  if (!check.ok) return failure(400, 'invalid_remote_url', check.reason);
  return listRemoteMcpTools(
    startRemoteMcpExchange({
      url: check.normalized,
      origin: check.origin,
      transport: params.transport ?? 'streamable-http',
      secret: params.secret,
      fetchFn: params.fetchFn ?? fetch,
      selfHost: params.selfHost,
      tracer: params.tracer,
      timeoutMs: params.timeoutMs,
    }),
  );
}
