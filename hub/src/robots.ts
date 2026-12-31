/** robots.txt for the requests the hub makes itself (APIs that need the owner's key). Nodes have their own check in Go. */
import { callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

const MAX_BYTES = 1024 * 1024; // matches internal/politeness max robots.txt read cap
const TIMEOUT_MS = 5_000;
const RETRY_DELAY_MS = 250;
const CACHE_TTL_RULES_MS = 3_600_000; // 1 hour for 2xx robots.txt
const CACHE_TTL_MISSING_MS = 86_400_000; // 24 hours for 4xx (non-429) or >5 redirects
const CACHE_TTL_DISTRESSED_MS = 60_000; // 60 seconds for 429, 5xx, mid-stream error, or timeout
const MAX_CACHE_ENTRIES = 512;

export type RobotsVerdict =
  | { allowed: true; crawlDelayMs?: number }
  | { allowed: false; reason: string; dnsNotFound?: true; crawlDelayMs?: number };

interface RobotsStep {
  ask?: true;
  again?: true;
  upgradedNext?: string;
  read?: true;
  allowed?: true;
  refusal?: string;
}

type CachedRobots =
  | { kind: 'rules'; text: string; truncated: boolean; expiresAt: number }
  | { kind: 'verdict'; verdict: RobotsVerdict; expiresAt: number };

interface FetchRobotsState {
  cache: Map<string, CachedRobots>;
  inFlight: Map<string, Promise<CachedRobots>>;
}

const stateByFetch = new WeakMap<typeof fetch, FetchRobotsState>();

function getRobotsState(fetchFn: typeof fetch): FetchRobotsState {
  let st = stateByFetch.get(fetchFn);
  if (!st) {
    st = { cache: new Map(), inFlight: new Map() };
    stateByFetch.set(fetchFn, st);
  }
  return st;
}

/** Clears cached robots.txt entries for a given fetch function (or global fetch). */
export function resetRobotsCacheForTests(fetchFn: typeof fetch = fetch): void {
  stateByFetch.delete(fetchFn);
}

function evaluateCached(entry: CachedRobots, page: URL, userAgent: string): RobotsVerdict {
  if (entry.kind === 'verdict') return entry.verdict;
  return checkRules(page, userAgent, entry.text, entry.truncated);
}

/**
 * Says whether robots.txt lets `userAgent` request `page`. Explicit 429, 5xx, and mid-stream read errors disallow for
 * 60 seconds; a 5-second tarpit timeout applies complete lines already received for 60 seconds; missing (4xx other than
 * 429) or >5 redirects proceed and cache for 24 hours.
 */
export async function checkRobotsTxt(
  page: URL,
  userAgent: string,
  fetchFn: typeof fetch,
  deadlineAt: number,
  selfHost = '',
): Promise<RobotsVerdict> {
  if (page.username || page.password) {
    return { allowed: false, reason: 'robots_unreachable: disallowed origin' };
  }
  const urlCheck = callCoreWasm<{ valid: boolean }>('photo_inspect', {
    mode: 'url',
    url: new URL('/', page.origin).href,
    selfHost,
  });
  if (!urlCheck.valid) {
    return { allowed: false, reason: 'robots_unreachable: disallowed origin' };
  }
  if (page.pathname === '/robots.txt') {
    return { allowed: true };
  }
  const now = Date.now();
  const state = getRobotsState(fetchFn);
  const cacheKey = page.origin.toLowerCase();
  const cached = state.cache.get(cacheKey);
  if (cached && now < cached.expiresAt) {
    return evaluateCached(cached, page, userAgent);
  }
  if (cached) {
    state.cache.delete(cacheKey);
  }
  const timeoutMs = Math.min(TIMEOUT_MS, deadlineAt - now);
  if (timeoutMs <= 0) return { allowed: false, reason: 'robots_unreachable: deadline exceeded' };

  let pending = state.inFlight.get(cacheKey);
  if (!pending) {
    pending = fetchRobotsForOrigin(page, userAgent, fetchFn, deadlineAt, selfHost, timeoutMs)
      .then((entry) => {
        if (state.cache.size >= MAX_CACHE_ENTRIES && !state.cache.has(cacheKey)) {
          const oldest = state.cache.keys().next().value;
          if (oldest !== undefined) state.cache.delete(oldest);
        }
        state.cache.set(cacheKey, entry);
        return entry;
      })
      .finally(() => {
        if (state.inFlight.get(cacheKey) === pending) {
          state.inFlight.delete(cacheKey);
        }
      });
    state.inFlight.set(cacheKey, pending);
  }
  const entry = await pending;
  return evaluateCached(entry, page, userAgent);
}

async function fetchRobotsForOrigin(
  page: URL,
  userAgent: string,
  fetchFn: typeof fetch,
  deadlineAt: number,
  selfHost: string,
  timeoutMs: number,
): Promise<CachedRobots> {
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
    return await Promise.race([readRobotsEntry(page, userAgent, fetchFn, deadlineAt, selfHost, controller.signal, progress), deadline]);
  } catch (e) {
    // Only the site's own missing DNS name means the site is gone; a redirect to a dead host does not.
    if (progress.redirects === 0) {
      const { reason } = callCoreWasm<{ reason: string }>('fetch_dns_not_found', { problem: e instanceof Error ? e.message : String(e) });
      if (reason) {
        return { kind: 'verdict', verdict: { allowed: false, reason, dnsNotFound: true }, expiresAt: Date.now() + CACHE_TTL_DISTRESSED_MS };
      }
    }
    if (progress.received !== undefined && !timedOut) {
      return {
        kind: 'verdict',
        verdict: { allowed: false, reason: 'robots_unreachable: mid-stream read error' },
        expiresAt: Date.now() + CACHE_TTL_DISTRESSED_MS,
      };
    }
    const text = progress.received?.() ?? '';
    return { kind: 'rules', text, truncated: true, expiresAt: Date.now() + CACHE_TTL_DISTRESSED_MS };
  } finally {
    clearTimeout(timer);
  }
}

/** What is known when the time runs out. */
type Progress = { redirects: number; received?: () => string };

function checkRules(page: URL, userAgent: string, text: string, truncated = false): RobotsVerdict {
  const verdict = callCoreWasmRaw<{ allowed: boolean; reason?: string; crawlDelayMs?: number }>(
    'robots_check',
    { userAgent, path: page.pathname + page.search, pathname: page.pathname, truncated },
    text,
  );
  const crawlDelayMs = typeof verdict.crawlDelayMs === 'number' && verdict.crawlDelayMs > 0 ? verdict.crawlDelayMs : undefined;
  return verdict.allowed === true
    ? { allowed: true, ...(crawlDelayMs ? { crawlDelayMs } : {}) }
    : { allowed: false, reason: verdict.reason ?? '', ...(crawlDelayMs ? { crawlDelayMs } : {}) };
}

async function readRobotsEntry(
  page: URL,
  userAgent: string,
  fetchFn: typeof fetch,
  deadlineAt: number,
  selfHost: string,
  signal: AbortSignal,
  progress: Progress,
): Promise<CachedRobots> {
  let url = new URL('/robots.txt', page.origin).href;
  let retried = false;
  const visited = new Set<string>([url]);
  /** What to do next, decided in Go (`politeness.RobotsAnswer`). */
  const step = (status: number, next: string) =>
    callCoreWasm<RobotsStep>('robots_step', {
      status,
      current: status === 0 ? '' : url,
      next,
      visited: status === 0 ? [] : [...visited],
      redirects: progress.redirects,
      retried,
      remainingMs: deadlineAt - Date.now(),
      selfHost,
    });
  for (let todo = step(0, url); ; ) {
    if (todo.refusal) {
      return { kind: 'verdict', verdict: { allowed: false, reason: todo.refusal }, expiresAt: Date.now() + CACHE_TTL_DISTRESSED_MS };
    }
    const resp = await fetchFn(url, {
      method: 'GET',
      headers: { 'user-agent': userAgent, accept: 'text/plain,*/*;q=0.8' },
      redirect: 'manual',
      signal,
    });
    const location = resp.headers.get('location')?.trim();
    const next = location ? (URL.parse(location, url)?.href ?? location) : '';
    todo = step(resp.status, next);
    if (todo.read) {
      const text = await readText(resp.body, signal, progress);
      return { kind: 'rules', text, truncated: false, expiresAt: Date.now() + CACHE_TTL_RULES_MS };
    }
    await resp.body?.cancel().catch(() => undefined);
    if (todo.allowed) {
      return { kind: 'verdict', verdict: { allowed: true }, expiresAt: Date.now() + CACHE_TTL_MISSING_MS };
    }
    if (todo.again) {
      retried = true;
      await new Promise((resolve) => setTimeout(resolve, RETRY_DELAY_MS));
    } else if (todo.ask) {
      progress.redirects++;
      url = todo.upgradedNext ?? next;
      visited.add(url);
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
