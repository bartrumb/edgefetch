/** robots.txt for the requests the hub makes itself (APIs that need the owner's key). Nodes have their own check in Go. */
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

const MAX_BYTES = 1024 * 1024; // matches internal/politeness max robots.txt read cap
const TIMEOUT_MS = 10_000;
const RETRY_DELAY_MS = 250;

export type RobotsVerdict = { allowed: true } | { allowed: false; reason: string; dnsNotFound?: true };

interface RobotsStep {
  ask?: true;
  again?: true;
  read?: true;
  allowed?: true;
  refusal?: string;
}

/**
 * Says whether robots.txt lets `userAgent` request `page`. A file that is missing (4xx) or does not arrive allows it, and
 * so do more than five redirects. Of a file that stops halfway, the whole lines that arrived count.
 */
export async function checkRobotsTxt(
  page: URL,
  userAgent: string,
  fetchFn: typeof fetch,
  deadlineAt: number,
  selfHost = '',
): Promise<RobotsVerdict> {
  const timeoutMs = Math.min(TIMEOUT_MS, deadlineAt - Date.now());
  if (timeoutMs <= 0) return { allowed: true };
  const controller = new AbortController();
  let timer: ReturnType<typeof setTimeout> | undefined;
  let timedOut = false;
  // Also ends the wait when fetchFn ignores the signal.
  const deadline = new Promise<never>((_, reject) => {
    timer = setTimeout(() => {
      timedOut = true;
      const err = new Error(`robots.txt timed out after ${timeoutMs}ms`);
      controller.abort(err);
      reject(err);
    }, timeoutMs);
  });
  const progress: Progress = { redirects: 0 };
  try {
    return await Promise.race([readAndCheck(page, userAgent, fetchFn, deadlineAt, selfHost, controller.signal, progress), deadline]);
  } catch (e) {
    // Only the site's own missing DNS name means the site is gone; a redirect to a dead host does not.
    if (progress.redirects === 0) {
      const { reason } = callCoreWasm<{ reason: string }>('fetch_dns_not_found', { problem: e instanceof Error ? e.message : String(e) });
      if (reason) return { allowed: false, reason, dnsNotFound: true };
    }
    if (progress.received !== undefined && !timedOut) {
      return { allowed: false, reason: 'robots_unreachable: mid-stream read error' };
    }
    const text = progress.received?.() ?? '';
    return checkRules(page, userAgent, text, true);
  } finally {
    clearTimeout(timer);
  }
}

/** What is known when the time runs out. */
type Progress = { redirects: number; received?: () => string };

function checkRules(page: URL, userAgent: string, text: string, truncated = false): RobotsVerdict {
  const verdict = callCoreWasmRaw<{ allowed: boolean; reason?: string }>(
    'robots_check',
    { userAgent, path: page.pathname + page.search, pathname: page.pathname, truncated },
    text,
  );
  return verdict.allowed === true ? { allowed: true } : { allowed: false, reason: verdict.reason ?? '' };
}

async function readAndCheck(
  page: URL,
  userAgent: string,
  fetchFn: typeof fetch,
  deadlineAt: number,
  selfHost: string,
  signal: AbortSignal,
  progress: Progress,
): Promise<RobotsVerdict> {
  let url = new URL('/robots.txt', page.origin).href;
  let retried = false;
  /** What to do next, decided in Go (`politeness.RobotsAnswer`). */
  const step = (status: number, next: string) =>
    callCoreWasm<RobotsStep>('robots_step', { status, next, redirects: progress.redirects, retried, remainingMs: deadlineAt - Date.now(), selfHost });
  for (let todo = step(0, url); ; ) {
    if (todo.refusal) return { allowed: false, reason: todo.refusal };
    const resp = await fetchFn(url, {
      method: 'GET',
      headers: { 'user-agent': userAgent, accept: 'text/plain,*/*;q=0.8' },
      redirect: 'manual',
      signal,
    });
    const location = resp.headers.get('location')?.trim();
    const next = location ? (URL.parse(location, url)?.href ?? '') : '';
    todo = step(resp.status, next);
    if (todo.read) return checkRules(page, userAgent, await readText(resp.body, signal, progress));
    await resp.body?.cancel().catch(() => undefined);
    if (todo.allowed) return { allowed: true };
    if (todo.again) {
      retried = true;
      await new Promise((resolve) => setTimeout(resolve, RETRY_DELAY_MS));
    } else if (todo.ask) {
      progress.redirects++;
      url = next;
    }
  }
}

/** Reads one byte more than the limit, so that the engine sees a longer file was cut and drops its last, partial line. */
async function readText(body: ReadableStream<Uint8Array> | null, signal: AbortSignal, progress: Progress): Promise<string> {
  if (!body) return '';
  const bytes = new Uint8Array(MAX_BYTES + 1);
  let length = 0;
  const received = () => new TextDecoder().decode(bytes.subarray(0, length));
  progress.received = received;
  const reader = body.getReader();
  const cancel = () => void reader.cancel().catch(() => undefined);
  signal.addEventListener('abort', cancel, { once: true });
  try {
    while (length < bytes.length) {
      const { done, value } = await reader.read();
      // Cancelling ends the read like the end of the file does, but then the last line may be cut.
      if (signal.aborted) throw signal.reason;
      if (done) break;
      const part = value.subarray(0, bytes.length - length);
      bytes.set(part, length);
      length += part.length;
    }
  } finally {
    signal.removeEventListener('abort', cancel);
    cancel();
  }
  return received();
}
