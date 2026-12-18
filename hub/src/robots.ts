/** robots.txt for the requests the hub makes itself (APIs that need the owner's key). Nodes have their own check in Go. */
import { DNS_NOT_FOUND_MESSAGE, isDnsNotFoundError, scrubResolverIpFromError } from './fetch-errors';
import { validatePublicHttpsTargetUrl } from './public-url';
import { callCoreWasmRaw } from './wasm-bridge';

const MAX_BYTES = 1024 * 1024; // what internal/politeness reads; RFC 9309 asks for at least 500 KiB
const TIMEOUT_MS = 10_000;
const MAX_REDIRECTS = 5;
const RETRY_DELAY_MS = 250;

export type RobotsVerdict = { allowed: true } | { allowed: false; reason: string; dnsNotFound?: true };

const unreachable = (why: string): RobotsVerdict => ({ allowed: false, reason: `robots_unreachable: ${why}` });

/**
 * Says whether robots.txt lets `userAgent` request `page`. A file that cannot be read in time refuses the request, a
 * missing one (4xx) allows it, and so do more than five redirects (RFC 9309, 2.3.1).
 */
export async function checkRobotsTxt(
  page: URL,
  userAgent: string,
  fetchFn: typeof fetch,
  deadlineAt: number,
  selfHost = '',
): Promise<RobotsVerdict> {
  const timeoutMs = Math.min(TIMEOUT_MS, deadlineAt - Date.now());
  if (timeoutMs <= 0) return unreachable('no time left to read robots.txt');
  const controller = new AbortController();
  let timer: ReturnType<typeof setTimeout> | undefined;
  // Also ends the wait when fetchFn ignores the signal.
  const deadline = new Promise<never>((_, reject) => {
    timer = setTimeout(() => {
      const err = new Error(`robots.txt timed out after ${timeoutMs}ms`);
      controller.abort(err);
      reject(err);
    }, timeoutMs);
  });
  const progress = { redirects: 0 };
  try {
    return await Promise.race([readAndCheck(page, userAgent, fetchFn, deadlineAt, selfHost, controller.signal, progress), deadline]);
  } catch (e) {
    const message = scrubResolverIpFromError(e instanceof Error ? e.message : String(e));
    // Only the site's own missing DNS name means the site is gone; a redirect to a dead host does not.
    if (progress.redirects === 0 && isDnsNotFoundError(undefined, message)) {
      return { allowed: false, reason: DNS_NOT_FOUND_MESSAGE, dnsNotFound: true };
    }
    return unreachable(`robots.txt unreachable (disallow assumed per RFC 9309): ${message}`);
  } finally {
    clearTimeout(timer);
  }
}

async function readAndCheck(
  page: URL,
  userAgent: string,
  fetchFn: typeof fetch,
  deadlineAt: number,
  selfHost: string,
  signal: AbortSignal,
  progress: { redirects: number },
): Promise<RobotsVerdict> {
  let url = new URL('/robots.txt', page.origin);
  let retried = false;
  for (;;) {
    if (!validatePublicHttpsTargetUrl(url.href, selfHost).ok) return unreachable('robots.txt disallowed redirect target');
    const resp = await fetchFn(url.href, {
      method: 'GET',
      headers: { 'user-agent': userAgent, accept: 'text/plain,*/*;q=0.8' },
      redirect: 'manual',
      signal,
    });
    if (resp.ok) {
      const text = await readText(resp.body, signal);
      const verdict = callCoreWasmRaw<{ allowed: boolean; aiInputBlocked: boolean }>(
        'robots_check',
        { userAgent, path: page.pathname + page.search },
        text,
      );
      if (verdict.allowed === true) return { allowed: true };
      return {
        allowed: false,
        reason: verdict.aiInputBlocked ? 'content-signal: ai-input=no in robots.txt' : `robots.txt disallowed ${page.pathname}`,
      };
    }
    await resp.body?.cancel().catch(() => undefined);
    if (resp.status >= 502 && resp.status <= 504 && !retried && deadlineAt - Date.now() > 400) {
      retried = true;
      await new Promise((resolve) => setTimeout(resolve, RETRY_DELAY_MS));
      continue;
    }
    if (resp.status >= 400 && resp.status < 500 && resp.status !== 429) return { allowed: true };
    const location = resp.status >= 300 && resp.status < 400 ? resp.headers.get('location')?.trim() : undefined;
    if (!location) return unreachable(`robots.txt returned HTTP ${resp.status} (disallow assumed per RFC 9309)`);
    const next = URL.parse(location, url);
    if (!next || !validatePublicHttpsTargetUrl(next.href, selfHost).ok) return unreachable('robots.txt disallowed redirect target');
    if (progress.redirects === MAX_REDIRECTS) return { allowed: true };
    progress.redirects++;
    url = next;
  }
}

/** Reads one byte more than the limit, so that the engine sees a longer file was cut and drops its last, partial line. */
async function readText(body: ReadableStream<Uint8Array> | null, signal: AbortSignal): Promise<string> {
  if (!body) return '';
  const bytes = new Uint8Array(MAX_BYTES + 1);
  let length = 0;
  const reader = body.getReader();
  const cancel = () => void reader.cancel().catch(() => undefined);
  signal.addEventListener('abort', cancel, { once: true });
  try {
    while (length < bytes.length) {
      const { done, value } = await reader.read();
      // Cancelling ends the read like the end of the file does, but then the rules are incomplete.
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
  return new TextDecoder().decode(bytes.subarray(0, length));
}
