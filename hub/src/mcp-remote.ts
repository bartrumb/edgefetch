/**
 * Speaks JSON-RPC with a remote MCP server: over Streamable HTTP, or over the older HTTP+SSE transport when that is all
 * a server has. Requests stay on the server's pinned origin and within one time and byte budget.
 */
import { readResponseCapped, TooLarge } from './bytes';
import { asciiUrl, isSafePublicHttpsUrl } from './mcp-registry';
import { sanitizeCallReply, type QueryMcpCallOutput, type ToolCallContext } from './mcp-sanitize';
import type { CachedMcpToolSchema, VaultSecretPayload } from './mcp-vault';
import { withOptionalSpan, type RequestTracer } from './otel';
import { HUB_VERSION } from './update-check';
import { callCoreWasm, callCoreWasmRaw, WasmInputBudgetExceededError } from './wasm-bridge';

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
  const { timeoutMs, ...server } = params;
  const budget = callCoreWasm<{ deadlineAt: number; remainingBytes: number }>('mcp_exchange_budget', {
    nowMs: Date.now(),
    ...(timeoutMs !== undefined ? { timeoutMs } : {}),
  });
  return { ...server, ...budget };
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

let cachedInitializeRpc: RpcRequest | null = null;
export function initializeRpc(): RpcRequest {
  if (!cachedInitializeRpc) {
    cachedInitializeRpc = callCoreWasm<{ rpc: RpcRequest }>('mcp_initialize_rpc', { version: HUB_VERSION }).rpc;
  }
  return cachedInitializeRpc;
}

/** `failure` is a name in `mcpfed.exchangeFailures`, which has the words for it. */
function failed(failure: string, httpStatus = 0): RemoteMcpFailure {
  const { problem } = callCoreWasm<{ problem: Omit<RemoteMcpFailure, 'ok'> }>('mcp_exchange_failed', { failure, httpStatus });
  return { ok: false, ...problem };
}

function connectionFailed({ origin, secret }: RemoteMcpExchange, err: unknown): RemoteMcpFailure {
  const thrown = err instanceof Error ? err.message : String(err);
  const { problem } = callCoreWasm<{ problem: Omit<RemoteMcpFailure, 'ok'> }>('mcp_exchange_failed', { thrown, origin, secret });
  return { ok: false, ...problem };
}

const discard = (response: Response) => response.body?.cancel().catch(() => undefined);

async function send(
  x: RemoteMcpExchange,
  url: string,
  rpc: RpcRequest | null,
  opts: Pick<RpcOptions, 'sessionId' | 'timeoutMs'> = {},
): Promise<{ ok: true; response: Response } | RemoteMcpFailure> {
  const remainingMs = Math.min(opts.timeoutMs ?? Infinity, x.deadlineAt - Date.now());
  if (remainingMs <= 25) return failed('timeout');
  const built = callCoreWasm<{ ok: boolean; headers?: Record<string, string>; error?: string }>('mcp_fed_build_outbound_headers', {
    secret: x.secret,
    targetOrigin: x.origin,
    sessionId: opts.sessionId ?? '',
    sse: !rpc,
  });
  if (!built.ok || !built.headers) return { ok: false, status: 502, error: 'origin_pin_violation', message: built.error ?? '' };
  const headers = new Headers(built.headers);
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
    return connectionFailed(x, err);
  }
  if (response.status === 401) {
    await discard(response);
    return { ...failed('unauthorized'), isUnauthorized: true };
  }
  return { ok: true, response };
}

/** Reads a body within the bytes that are left. */
async function readBody(x: RemoteMcpExchange, response: Response): Promise<{ ok: true; text: string } | RemoteMcpFailure> {
  try {
    const bytes = await readResponseCapped(response, Math.max(1, x.remainingBytes));
    x.remainingBytes -= bytes.byteLength;
    return { ok: true, text: new TextDecoder().decode(bytes) };
  } catch (err) {
    return failed(err instanceof TooLarge ? 'too_large' : 'unreadable');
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
  try {
    if (!opts.call) {
      const read = callCoreWasmRaw<{ found: boolean; depthExceeded: boolean; rpc?: Record<string, unknown> }>(
        'mcp_fed_parse_remote_rpc',
        meta,
        text,
      );
      if (read.depthExceeded) return failed('too_deep');
      return read.found && read.rpc ? { ok: true, rpc: read.rpc } : null;
    }
    const read = callCoreWasmRaw<{
      found: boolean;
      depthExceeded?: boolean;
      needsSessionInit?: boolean;
      call?: QueryMcpCallOutput;
    }>(
      'mcp_fed_parse_and_sanitize_call_result',
      { ...meta, allowSessionRetry: opts.mayStartSession === true, ...opts.call, secret: x.secret },
      text,
    );
    if (read.depthExceeded) return failed('too_deep');
    if (read.needsSessionInit) return { ok: true, rpc: null, needsSessionInit: true };
    return read.call ? { ok: true, rpc: null, call: read.call } : null;
  } catch (err) {
    if (err instanceof WasmInputBudgetExceededError) return failed('too_large');
    throw err;
  }
}

/** Resolves an address that the server named. Empty when the request may not go there. */
const serverAddress = (x: RemoteMcpExchange, base: string, address: string): string =>
  callCoreWasm<{ url: string }>('mcp_server_address', {
    base,
    address: asciiUrl(address),
    origin: x.origin,
    selfHost: x.selfHost ?? '',
  }).url;

const rpcSpan = <T>(x: RemoteMcpExchange, rpc: RpcRequest, transport: McpTransport, run: () => Promise<T>): Promise<T> =>
  withOptionalSpan(
    x.tracer,
    'edgefetch.mcp.rpc',
    { 'mcp.rpc_method': rpc.method, 'mcp.transport': transport, 'url.full': x.origin },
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

    const step = callCoreWasm<{
      action: 'redirect' | 'fallback_sse' | 'done' | 'fail' | 'read_body';
      nextUrl?: string;
      sessionId?: string;
      problem?: Omit<RemoteMcpFailure, 'ok'>;
    }>('mcp_server_http_step', {
      baseUrl: url,
      origin: x.origin,
      selfHost: x.selfHost ?? '',
      status,
      location: asciiUrl(response.headers.get('location') ?? ''),
      sessionHeader: response.headers.get('mcp-session-id') ?? '',
      prevSessionId: opts.sessionId ?? '',
      redirects,
      hasId: rpc.id !== undefined,
    });
    if (step.action === 'redirect' && step.nextUrl) {
      await discard(response);
      url = step.nextUrl;
      continue;
    }
    if (step.action === 'fallback_sse') {
      await discard(response);
      return null;
    }
    if (step.action === 'fail' && step.problem) {
      await discard(response);
      return { ok: false, ...step.problem };
    }
    const session = step.sessionId ? { sessionId: step.sessionId } : {};
    if (step.action === 'done') {
      await discard(response);
      return { ok: true, rpc: null, ...session };
    }
    const body = await readBody(x, response);
    if (!body.ok) return body;
    const reply = readReply(x, response, body.text, rpc.id!, opts);
    if (reply) return reply.ok ? { ...reply, ...session } : reply;
    return response.ok ? failed('no_reply') : failed('http', status);
  }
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
      return failed('http', sent.response.status);
    }
    const session = new LegacySseSession(x, sent.response.body);
    const problem = await session.readEndpoint();
    if (!problem) return { ok: true, session };
    await session.close();
    return problem;
  }

  private async readEndpoint(): Promise<RemoteMcpFailure | null> {
    for (;;) {
      if (this.text || this.ended) {
        let parsed: { address: string; found: boolean; consumed: number };
        try {
          parsed = callCoreWasmRaw('mcp_server_sse_endpoint', { ended: this.ended }, this.text);
        } catch (err) {
          if (err instanceof WasmInputBudgetExceededError) return failed('too_large');
          throw err;
        }
        if (parsed.consumed > 0) this.text = this.text.slice(parsed.consumed);
        if (parsed.found) {
          this.endpoint = parsed.address && serverAddress(this.x, this.x.url, parsed.address);
          return this.endpoint ? null : failed(parsed.address ? 'other_endpoint' : 'no_endpoint');
        }
      }
      if (this.ended) return failed('no_endpoint');
      const problem = await this.readEvents();
      if (problem) return problem;
    }
  }

  /** Waits until another event has arrived whole, or the stream ends. */
  private async readEvents(): Promise<RemoteMcpFailure | null> {
    for (;;) {
      // A blank line can begin in the text from before.
      const from = Math.max(0, this.text.length - 2);
      const problem = await this.readMore();
      if (problem || this.ended || /\n\r?\n/.test(this.text.slice(from))) return problem;
    }
  }

  private async readMore(): Promise<RemoteMcpFailure | null> {
    if (Date.now() >= this.x.deadlineAt) return failed('timeout');
    let chunk: ReadableStreamReadResult<Uint8Array>;
    try {
      chunk = await this.reader.read();
    } catch (err) {
      return connectionFailed(this.x, err);
    }
    if (chunk.done) {
      this.text += this.decoder.decode();
      this.ended = true;
      return null;
    }
    this.x.remainingBytes -= chunk.value.byteLength;
    if (this.x.remainingBytes <= 0) {
      await this.reader.cancel().catch(() => undefined);
      return failed('too_large');
    }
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
      return failed('redirect', response.status);
    }
    if (rpc.id === undefined) {
      await discard(response);
      return { ok: true, rpc: null };
    }
    // Most servers answer 202 and reply on the stream. Some put the reply in the response.
    const body = await readBody(x, response);
    if (!body.ok) return body;
    if (body.text.trim()) {
      const reply = readReply(x, response, body.text, rpc.id, { ...(opts.call ? { call: opts.call } : {}) });
      if (reply) return reply;
    }
    if (!response.ok) return failed('http', response.status);

    for (;;) {
      if (this.text || this.ended) {
        let parsed: { rpc: Record<string, unknown> | null; consumed: number };
        try {
          parsed = callCoreWasmRaw('mcp_fed_parse_sse_rpc', { expectedId: rpc.id, ended: this.ended }, this.text);
        } catch (err) {
          if (err instanceof WasmInputBudgetExceededError) return failed('too_large');
          throw err;
        }
        if (parsed.consumed > 0) this.text = this.text.slice(parsed.consumed);
        if (parsed.rpc) {
          if (!opts.call) return { ok: true, rpc: parsed.rpc };
          try {
            return { ok: true, rpc: parsed.rpc, call: sanitizeCallReply(parsed.rpc, opts.call, x.secret) };
          } catch (err) {
            if (err instanceof WasmInputBudgetExceededError) return failed('too_large');
            throw err;
          }
        }
      }
      if (this.ended) return failed('no_reply');
      const problem = await this.readEvents();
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

interface RemoteMcpToolList {
  ok: true;
  tools: CachedMcpToolSchema[];
  serverInfo?: { name?: string; version?: string };
  promptInjectionScrubbed: boolean;
}

/** Reads the answers to initialize and, when the server was asked, to tools/list. */
function readToolList(x: RemoteMcpExchange, initialized: RemoteMcpReply, listed: RemoteMcpReply | null): RemoteMcpToolList | RemoteMcpFailure {
  try {
    const { problem, ...list } = callCoreWasmRaw<Omit<RemoteMcpToolList, 'ok'> & { problem?: Omit<RemoteMcpFailure, 'ok'> }>(
      'mcp_server_tools',
      { initialized: initialized.rpc, origin: x.origin, secret: x.secret },
      JSON.stringify(listed?.rpc ?? null),
    );
    return problem ? { ok: false, ...problem } : { ok: true, ...list };
  } catch (err) {
    if (err instanceof WasmInputBudgetExceededError) return failed('too_large');
    throw err;
  }
}

/** Finishes the handshake that `initialized` began, and lists the tools. */
async function listAfterInitialize(
  x: RemoteMcpExchange,
  initialized: RemoteMcpReply | RemoteMcpFailure,
  notifyServer: boolean,
  request: (rpc: RpcRequest, timeoutMs?: number) => Promise<RemoteMcpReply | RemoteMcpFailure>,
): Promise<RemoteMcpToolList | RemoteMcpFailure> {
  if (!initialized.ok) return initialized;
  if (initialized.rpc?.error) return readToolList(x, initialized, null);
  if (notifyServer) await request({ method: 'notifications/initialized' }, 5_000);
  const listed = await request({ id: 'ef-tools-1', method: 'tools/list', params: {} });
  return listed.ok ? readToolList(x, initialized, listed) : listed;
}

export async function listRemoteMcpTools(x: RemoteMcpExchange): Promise<RemoteMcpToolList | RemoteMcpFailure> {
  const initRpc = initializeRpc();
  if (x.transport !== 'sse') {
    const initialized = await rpcSpan(x, initRpc, 'streamable-http', () => sendOverHttp(x, initRpc, {}));
    if (initialized) {
      const session = initialized.ok && initialized.sessionId ? { sessionId: initialized.sessionId } : {};
      return listAfterInitialize(x, initialized, 'sessionId' in session, (rpc, timeoutMs) =>
        sendRemoteMcpRpc(x, rpc, { ...session, ...(timeoutMs ? { timeoutMs } : {}) }),
      );
    }
  }
  return inLegacySession(x, async (session) =>
    listAfterInitialize(x, await session.request(initRpc), true, (rpc, timeoutMs) =>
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
  if (!check.ok) return { ok: false, status: 400, error: 'invalid_remote_url', message: check.reason };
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
