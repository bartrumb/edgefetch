// Fetch-track providers. Each one turns a URL into Markdown with a live fetch (provider caches disabled where the API
// allows it), using the provider's documented single-page extract endpoint. Keys come from the environment only.
//
// pricePerPageUsd is the list price of one successful page, used for "$ per 1K correct pages". Sources:
// - Tavily Extract: 1 credit per 5 URLs (basic) or 2 per 5 (advanced), $0.008 per PAYG credit
//   (https://docs.tavily.com/documentation/api-credits).
// - Firecrawl scrape: 1 credit per page; $0.00099 per credit on the Standard plan, $99 / 100K
//   (https://www.firecrawl.dev/pricing). Firecrawl has no pay-as-you-go price.
// - TinyFetch: free, 1,000 successful URLs a day (https://www.tinyfish.ai/pricing).
// - EdgeFetch: self-hosted, so null (no list price). Report your own node and Worker costs alongside the score.

const TIMEOUT_MS = 90_000;

async function postJson(url, headers, body) {
  const started = performance.now();
  const res = await fetch(url, {
    method: 'POST',
    headers: { 'content-type': 'application/json', accept: 'application/json', ...headers },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(TIMEOUT_MS),
  });
  const text = await res.text();
  const ms = performance.now() - started;
  let json = null;
  try {
    json = JSON.parse(text);
  } catch {
    // Non-JSON error page; kept as the error detail below.
  }
  return { status: res.status, ok: res.ok, json, raw: json ? '' : text.slice(0, 300), ms };
}

export const PROVIDERS = {
  edgefetch: {
    env: ['EDGEFETCH_URL', 'EDGEFETCH_API_KEY'],
    minGapMs: 0,
    pricePerPageUsd: null,
    async fetch(url) {
      const base = process.env.EDGEFETCH_URL.replace(/\/+$/, '');
      const r = await postJson(
        `${base}/v1/scrape`,
        { authorization: `Bearer ${process.env.EDGEFETCH_API_KEY}` },
        { url, formats: ['markdown'], maxChars: 500_000, maxAgeMs: 0 },
      );
      const body = r.json ?? {};
      return {
        ...r,
        text: typeof body.markdown === 'string' ? body.markdown : '',
        error: r.ok && body.ok !== false ? undefined : String(body.error ?? body.message ?? r.raw ?? r.status),
        meta: { extractorId: body.extractorId ?? null, contentState: body.contentState ?? null, via: body.via ?? null },
      };
    },
  },

  tavily_basic: tavilyProvider('basic', 0.0016),
  tavily_advanced: tavilyProvider('advanced', 0.0032),

  firecrawl: {
    env: ['FIRECRAWL_API_KEY'],
    // Free plan: 10 scrapes a minute.
    minGapMs: 6_500,
    pricePerPageUsd: 0.00099,
    async fetch(url) {
      const r = await postJson(
        'https://api.firecrawl.dev/v2/scrape',
        { authorization: `Bearer ${process.env.FIRECRAWL_API_KEY}` },
        { url, formats: ['markdown'], onlyMainContent: true, maxAge: 0 },
      );
      const body = r.json ?? {};
      return {
        ...r,
        text: typeof body.data?.markdown === 'string' ? body.data.markdown : '',
        error: r.ok && body.success !== false ? undefined : String(body.error ?? r.raw ?? r.status),
        meta: { statusCode: body.data?.metadata?.statusCode ?? null },
      };
    },
  },

  tinyfish: {
    env: ['TINYFISH_API_KEY'],
    // Free tier: 150 URLs a minute.
    minGapMs: 500,
    pricePerPageUsd: 0,
    async fetch(url) {
      const r = await postJson(
        'https://api.fetch.tinyfish.ai',
        { 'x-api-key': process.env.TINYFISH_API_KEY },
        { urls: [url], format: 'markdown', ttl: 0 },
      );
      const body = r.json ?? {};
      const result = Array.isArray(body.results) ? body.results[0] : undefined;
      const failure = Array.isArray(body.errors) ? body.errors[0] : undefined;
      return {
        ...r,
        text: typeof result?.text === 'string' ? result.text : '',
        error: result ? undefined : String(failure?.error ?? failure?.message ?? failure?.code ?? r.raw ?? r.status),
        meta: { finalUrl: result?.final_url ?? null },
      };
    },
  },
};

function tavilyProvider(depth, pricePerPageUsd) {
  return {
    env: ['TAVILY_API_KEY'],
    minGapMs: 1_000,
    pricePerPageUsd,
    async fetch(url) {
      const r = await postJson(
        'https://api.tavily.com/extract',
        { authorization: `Bearer ${process.env.TAVILY_API_KEY}` },
        { urls: [url], extract_depth: depth, format: 'markdown' },
      );
      const body = r.json ?? {};
      const result = Array.isArray(body.results) ? body.results[0] : undefined;
      const failure = Array.isArray(body.failed_results) ? body.failed_results[0] : undefined;
      return {
        ...r,
        text: typeof result?.raw_content === 'string' ? result.raw_content : '',
        error: result ? undefined : String(failure?.error ?? body.detail?.error ?? r.raw ?? r.status),
        meta: {},
      };
    },
  };
}
